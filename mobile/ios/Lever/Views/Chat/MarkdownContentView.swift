import CoreText
import os
import SwiftUI
import Textual
import UIKit

/// Bounded thread-safe LRU storage (protected externally by `OSAllocatedUnfairLock`).
/// Unlike `NSCache`, this retains warm entries across brief app backgrounding while still
/// enforcing strict entry & cost bounds and releasing everything on OS memory warnings.
private final class BoundedLRUCache<Value> {
    private final class Node {
        let key: String
        var value: Value
        var cost: Int
        weak var prev: Node?
        var next: Node?

        init(key: String, value: Value, cost: Int) {
            self.key = key
            self.value = value
            self.cost = cost
        }
    }

    private let countLimit: Int
    private let totalCostLimit: Int
    private var map: [String: Node] = [:]
    private var head: Node?
    private var tail: Node?
    private var totalCost: Int = 0

    init(countLimit: Int, totalCostLimit: Int) {
        self.countLimit = max(1, countLimit)
        self.totalCostLimit = max(1024, totalCostLimit)
    }

    func contains(_ key: String) -> Bool {
        map[key] != nil
    }

    func get(_ key: String) -> Value? {
        guard let node = map[key] else { return nil }
        moveToHead(node)
        return node.value
    }

    func set(_ key: String, value: Value, cost: Int) {
        let clampedCost = max(64, cost)
        if let existing = map[key] {
            existing.value = value
            totalCost += clampedCost - existing.cost
            existing.cost = clampedCost
            moveToHead(existing)
        } else {
            let node = Node(key: key, value: value, cost: clampedCost)
            map[key] = node
            totalCost += clampedCost
            insertAtHead(node)
        }
        evictIfNeeded()
    }

    func removeAll() {
        map.removeAll(keepingCapacity: true)
        head = nil
        tail = nil
        totalCost = 0
    }

    private func insertAtHead(_ node: Node) {
        node.prev = nil
        node.next = head
        head?.prev = node
        head = node
        if tail == nil {
            tail = node
        }
    }

    private func moveToHead(_ node: Node) {
        guard head !== node else { return }
        let prev = node.prev
        let next = node.next
        prev?.next = next
        next?.prev = prev
        if tail === node {
            tail = prev
        }
        node.prev = nil
        node.next = head
        head?.prev = node
        head = node
    }

    private func evictIfNeeded() {
        while map.count > countLimit || (totalCost > totalCostLimit && map.count > 1) {
            guard let victim = tail else { break }
            map.removeValue(forKey: victim.key)
            totalCost -= victim.cost
            let prev = victim.prev
            prev?.next = nil
            victim.prev = nil
            victim.next = nil
            tail = prev
            if tail == nil {
                head = nil
            }
        }
    }
}

enum MarkdownTableColumnAlignment: Sendable, Hashable {
    case leading
    case center
    case trailing

    var textAlignment: NSTextAlignment {
        switch self {
        case .leading: return .left
        case .center: return .center
        case .trailing: return .right
        }
    }
}

/// Pre-built synchronous GFM table payload shared across streaming (`DirectMarkdownNode`)
/// and finalized (`InlineMarkdownBlock`) render paths so tables compute exact Frame-0
/// column widths and row heights without multi-pass SwiftUI `@State` waterfalls.
struct MarkdownTableData: Sendable, Equatable {
    struct Row: Sendable {
        let isHeader: Bool
        let cells: [SendableAttributedString]
    }

    let key: String
    let alignments: [MarkdownTableColumnAlignment]
    let rows: [Row]
    let plainFallback: String
    let flattenedAttributed: SendableAttributedString?

    var columnCount: Int { alignments.count }

    static func == (lhs: MarkdownTableData, rhs: MarkdownTableData) -> Bool {
        lhs.key == rhs.key
    }
}

/// Pre-split synchronous Markdown AST for Frame-0 layout without Textual's multi-frame
/// `@State` + `.onChange(initial: true)` empty-height waterfall (`StructuredText` -> `WithInlineStyle` -> `TextFragment`).
indirect enum DirectMarkdownNode: Sendable, Equatable {
    case paragraph(assistant: AttributedString, user: AttributedString)
    case heading(level: Int, assistant: AttributedString, user: AttributedString)
    case codeBlock(language: String, code: String)
    case table(assistant: MarkdownTableData, user: MarkdownTableData)
    case blockQuote([DirectMarkdownNode])
    case unorderedList(depth: Int, items: [[DirectMarkdownNode]])
    case orderedList(items: [OrderedItem])
    case thematicBreak

    struct OrderedItem: Sendable, Equatable {
        let ordinal: Int
        let blocks: [DirectMarkdownNode]
    }
}

/// Immutable wrapper allowing pre-built, non-mutated `NSAttributedString` snapshots
/// constructed off the main thread to be stored on `PreparedMarkdown` under Swift 6.
final class SendableAttributedString: @unchecked Sendable {
    let value: NSAttributedString

    nonisolated init(_ value: NSAttributedString) {
        self.value = value
    }
}

/// Textual calls its parser during SwiftUI updates. Give it the result of a
/// background parse:
/// - Streaming snapshots pre-build `directBlocks` (pure SwiftUI `Text`) for lightweight incremental frames.
/// - Completed messages pre-build `assistantInlineBlocks` / `userInlineBlocks` off the main thread
///   so Frame-0 and 120Hz scrolling do zero `NSAttributedString` construction on the UI thread.
struct PreparedMarkdown: MarkupParser, Sendable {
    let source: String
    let sourceKey: String
    let value: AttributedString
    let directBlocks: [DirectMarkdownNode]?
    let assistantInlineBlocks: [InlineMarkdownBlock]?
    let userInlineBlocks: [InlineMarkdownBlock]?
    let hasUserVariant: Bool

    nonisolated init(
        source: String,
        sourceKey: String? = nil,
        value: AttributedString,
        directBlocks: [DirectMarkdownNode]? = nil,
        assistantInlineBlocks: [InlineMarkdownBlock]? = nil,
        userInlineBlocks: [InlineMarkdownBlock]? = nil,
        hasUserVariant: Bool = true
    ) {
        self.source = source
        self.sourceKey = sourceKey ?? "\(source.utf8.count)|\(MarkdownFastHash.fnv1a64(source))"
        self.value = value
        self.directBlocks = directBlocks
        self.assistantInlineBlocks = assistantInlineBlocks
        self.userInlineBlocks = userInlineBlocks
        self.hasUserVariant = hasUserVariant
    }

    func attributedString(for input: String) throws -> AttributedString { value }
}

private enum MarkdownFastHash {
    static let offsetBasis: UInt64 = 14_695_981_039_346_656_037
    static let prime: UInt64 = 1_099_511_628_211

    static func fnv1a64(_ text: String) -> UInt64 {
        var hash = offsetBasis
        combine(&hash, string: text)
        return hash
    }

    static func combine(_ hash: inout UInt64, byte: UInt8) {
        hash ^= UInt64(byte)
        hash &*= prime
    }

    static func combine(_ hash: inout UInt64, int value: Int) {
        var v = UInt64(bitPattern: Int64(value))
        for _ in 0..<8 {
            hash ^= (v & 0xFF)
            hash &*= prime
            v >>= 8
        }
    }

    static func combine(_ hash: inout UInt64, string: String) {
        for b in string.utf8 {
            hash ^= UInt64(b)
            hash &*= prime
        }
    }
}

final class CachedMarkdownParser: @unchecked Sendable {
    static let shared = CachedMarkdownParser()

    private struct State {
        var finalCache = BoundedLRUCache<PreparedMarkdown>(countLimit: 900, totalCostLimit: 24 * 1024 * 1024)
        var streamingCache = BoundedLRUCache<PreparedMarkdown>(countLimit: 128, totalCostLimit: 8 * 1024 * 1024)
        var inFlightFinal: [String: Task<PreparedMarkdown, Error>] = [:]
        var inFlightStreaming: [String: Task<PreparedMarkdown, Error>] = [:]
        var mathFormulaCache = BoundedLRUCache<AttributedString>(countLimit: 256, totalCostLimit: 2 * 1024 * 1024)
    }

    private let state = OSAllocatedUnfairLock(initialState: State())
    private var memoryWarningObserver: NSObjectProtocol?

    private init() {
        memoryWarningObserver = NotificationCenter.default.addObserver(
            forName: UIApplication.didReceiveMemoryWarningNotification,
            object: nil,
            queue: nil
        ) { [weak self] _ in
            self?.clearCaches()
        }
    }

    func cached(_ input: String, forUserBubble: Bool = false) -> PreparedMarkdown? {
        state.withLock { st in
            if let hit = st.finalCache.get(input), (!forUserBubble || hit.hasUserVariant) {
                return hit
            }
            if let streamHit = st.streamingCache.get(input),
               streamHit.source == input,
               (!forUserBubble || streamHit.hasUserVariant) {
                if streamHit.hasUserVariant {
                    st.finalCache.set(input, value: streamHit, cost: max(256, input.utf8.count * 6))
                }
                return streamHit
            }
            return nil
        }
    }

    func cachedStreaming(for rawText: String) -> PreparedMarkdown? {
        state.withLock { st in
            if let hit = st.streamingCache.get(rawText) {
                return hit
            }
            if let finalHit = st.finalCache.get(rawText), finalHit.directBlocks != nil {
                return finalHit
            }
            return nil
        }
    }

    func clearCaches() {
        state.withLock { st in
            st.finalCache.removeAll()
            st.streamingCache.removeAll()
            st.mathFormulaCache.removeAll()
        }
        MarkdownSegmentSplitter.clearCache()
        Task { @MainActor in
            InlineMarkdownBlockCache.shared.clear()
            InlineTextSizeCache.shared.clear()
            MarkdownTableMetricsCache.shared.clear()
            InlineSelectableTextViewPool.shared.clear()
        }
    }

    func clearAll() {
        let tasksToCancel: ([Task<PreparedMarkdown, Error>], [Task<PreparedMarkdown, Error>]) = state.withLock { st in
            let finalTasks = Array(st.inFlightFinal.values)
            let streamTasks = Array(st.inFlightStreaming.values)
            st.inFlightFinal.removeAll()
            st.inFlightStreaming.removeAll()
            st.finalCache.removeAll()
            st.streamingCache.removeAll()
            st.mathFormulaCache.removeAll()
            return (finalTasks, streamTasks)
        }
        for t in tasksToCancel.0 { t.cancel() }
        for t in tasksToCancel.1 { t.cancel() }
        MarkdownSegmentSplitter.clearCache()
        Task { @MainActor in
            InlineMarkdownBlockCache.shared.clear()
            InlineTextSizeCache.shared.clear()
            MarkdownTableMetricsCache.shared.clear()
            InlineSelectableTextViewPool.shared.clear()
        }
    }

    /// Parses a single streaming snapshot directly inside the caller's task so cancellation
    /// stops work immediately (used by `StreamingMarkdownCoordinator`'s single-flight loop).
    func parseStreamingDirect(
        _ rawText: String,
        normalize: Bool = true,
        includeUserVariant: Bool = false
    ) async throws -> PreparedMarkdown {
        if let hit = cachedStreaming(for: rawText), (!includeUserVariant || hit.hasUserVariant) {
            return hit
        }
        try Task.checkCancellation()
        let source = normalize ? StreamingMarkdownNormalizer.normalize(rawText) : rawText
        try Task.checkCancellation()
        let prepared = try await Self.parsePreparedUncached(
            source: source,
            rawInput: source,
            includeUserVariant: includeUserVariant,
            buildDirectBlocks: true,
            buildInlineBlocks: false
        )
        try Task.checkCancellation()
        state.withLock { st in
            let estCost = max(256, source.utf8.count * (includeUserVariant ? 6 : 4))
            st.streamingCache.set(rawText, value: prepared, cost: estCost)
        }
        return prepared
    }

    func prepareFinal(_ input: String, cacheFinal: Bool, priority: TaskPriority = .userInitiated) async throws -> PreparedMarkdown {
        guard cacheFinal else {
            return try await Self.parsePreparedUncached(
                source: input,
                rawInput: input,
                includeUserVariant: true,
                buildDirectBlocks: false,
                buildInlineBlocks: true
            )
        }
        enum Lookup {
            case hit(PreparedMarkdown)
            case task(Task<PreparedMarkdown, Error>)
        }
        let lookup: Lookup = state.withLock { st in
            if let hit = st.finalCache.get(input) {
                return .hit(hit)
            }
            if let existing = st.inFlightFinal[input] {
                return .task(existing)
            }
            let created = Task.detached(priority: priority) { [weak self] () throws -> PreparedMarkdown in
                do {
                    let prepared = try await Self.parsePreparedUncached(
                        source: input,
                        rawInput: input,
                        includeUserVariant: true,
                        buildDirectBlocks: false,
                        buildInlineBlocks: true
                    )
                    self?.state.withLock { st in
                        st.finalCache.set(input, value: prepared, cost: max(256, input.utf8.count * 6))
                        st.inFlightFinal.removeValue(forKey: input)
                    }
                    return prepared
                } catch {
                    self?.state.withLock { st in
                        _ = st.inFlightFinal.removeValue(forKey: input)
                    }
                    throw error
                }
            }
            st.inFlightFinal[input] = created
            return .task(created)
        }
        switch lookup {
        case .hit(let value):
            return value
        case .task(let task):
            return try await Self.awaitWithCallerCancellation(task)
        }
    }

    func prepare(_ rawText: String, streaming: Bool, priority: TaskPriority = .userInitiated) async throws -> PreparedMarkdown {
        if !streaming {
            return try await prepareFinal(rawText, cacheFinal: true, priority: priority)
        }
        return try await parseStreamingDirect(rawText, includeUserVariant: false)
    }

    /// Parses uncached markdown chunks in bounded parallel off the main thread.
    /// When `timeout` is provided, returns once either all chunks finish or the budget elapses
    /// (allowing any remaining giant documents to finish warming in the background).
    func prewarmNow(
        final: [String],
        streaming: [String] = [],
        maxConcurrent: Int = 4,
        priority: TaskPriority = .userInitiated,
        timeout: Duration? = nil
    ) async {
        let missing = filterUncached(final: final, streaming: streaming)
        guard !missing.isEmpty else { return }

        let worker = Task.detached(priority: priority) { [weak self] in
            guard let self else { return }
            await self.runPrewarmPool(missing, maxConcurrent: maxConcurrent, priority: priority, stopOnCancel: false)
        }
        await Self.wait(for: worker, timeout: timeout)
    }

    func prewarmBackground(
        final: [String],
        streaming: [String] = [],
        maxConcurrent: Int = 2
    ) {
        let missing = filterUncached(final: final, streaming: streaming)
        guard !missing.isEmpty else { return }

        Task.detached(priority: .utility) { [weak self] in
            guard let self else { return }
            await self.runPrewarmPool(missing, maxConcurrent: maxConcurrent, priority: .utility, stopOnCancel: true)
        }
    }

    func prewarm(_ inputs: [String]) {
        let cleaned = inputs
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
        prewarmBackground(final: cleaned)
    }

    private func filterUncached(final: [String], streaming: [String]) -> [(text: String, streaming: Bool)] {
        state.withLock { st in
            var result: [(text: String, streaming: Bool)] = []
            result.reserveCapacity(streaming.count + final.count)
            var seenStream = Set<String>()
            for raw in streaming where !raw.isEmpty {
                if seenStream.insert(raw).inserted, !st.streamingCache.contains(raw) {
                    result.append((raw, true))
                }
            }
            var seenFinal = Set<String>()
            for raw in final where !raw.isEmpty {
                if seenFinal.insert(raw).inserted, !st.finalCache.contains(raw) {
                    result.append((raw, false))
                }
            }
            return result
        }
    }

    private func runPrewarmPool(
        _ work: [(text: String, streaming: Bool)],
        maxConcurrent: Int,
        priority: TaskPriority,
        stopOnCancel: Bool
    ) async {
        guard !work.isEmpty else { return }
        let limit = max(1, min(maxConcurrent, work.count))
        await withTaskGroup(of: Void.self) { group in
            var nextIndex = 0
            for _ in 0..<limit {
                let item = work[nextIndex]
                nextIndex += 1
                group.addTask(priority: priority) {
                    _ = try? await self.prepare(item.text, streaming: item.streaming, priority: priority)
                }
            }
            while await group.next() != nil {
                if stopOnCancel && Task.isCancelled { break }
                if nextIndex < work.count {
                    let item = work[nextIndex]
                    nextIndex += 1
                    group.addTask(priority: priority) {
                        _ = try? await self.prepare(item.text, streaming: item.streaming, priority: priority)
                    }
                }
            }
        }
    }

    private static func parsePreparedUncached(
        source: String,
        rawInput: String,
        includeUserVariant: Bool = true,
        buildDirectBlocks: Bool = false,
        buildInlineBlocks: Bool = true
    ) async throws -> PreparedMarkdown {
        try Task.checkCancellation()
        let parsedInput = StreamingMarkdownNormalizer.escapeSingleTildes(rawInput)
        let base = try AttributedString(markdown: parsedInput, including: \.textual)
        let (parsed, hasMath): (AttributedString, Bool)
        if mayContainMath(rawInput) {
            (parsed, hasMath) = try await expandMath(in: base)
        } else {
            parsed = base
            hasMath = false
        }
        try Task.checkCancellation()
        let sourceKey = "\(source.utf8.count)|\(MarkdownFastHash.fnv1a64(source))"
        let directBlocks = (buildDirectBlocks && !hasMath)
            ? DirectMarkdownBuilder.extract(from: parsed, includeUserVariant: includeUserVariant)
            : nil
        var assistantInlineBlocks: [InlineMarkdownBlock]? = nil
        var userInlineBlocks: [InlineMarkdownBlock]? = nil
        if buildInlineBlocks {
            assistantInlineBlocks = InlineMarkdownBuilder.buildBlocks(
                from: parsed,
                cachePrefix: "0|p|\(sourceKey)",
                isUserBubble: false,
                textColor: InlineMarkdownBuilder.assistantPrimaryColor,
                foregroundTag: "p",
                compactSpacing: false
            )
            // Pre-build the user-bubble variant off the main thread for prompts and pasted logs/code;
            // exceptionally large (>64KB) pastes still build cleanly on demand via InlineMarkdownBlockCache.
            if includeUserVariant && rawInput.utf8.count <= 65_536 {
                userInlineBlocks = InlineMarkdownBuilder.buildBlocks(
                    from: parsed,
                    cachePrefix: "1|u|\(sourceKey)",
                    isUserBubble: true,
                    textColor: InlineMarkdownBuilder.userPrimaryColor,
                    foregroundTag: "u",
                    compactSpacing: false
                )
            }
        }
        return PreparedMarkdown(
            source: source,
            sourceKey: sourceKey,
            value: parsed,
            directBlocks: directBlocks,
            assistantInlineBlocks: assistantInlineBlocks,
            userInlineBlocks: userInlineBlocks,
            hasUserVariant: includeUserVariant || (directBlocks == nil && !buildDirectBlocks)
        )
    }

    private static func mayContainMath(_ input: String) -> Bool {
        guard let first = input.firstIndex(of: "$") else { return false }
        return input[input.index(after: first)...].contains("$")
    }

    // Textual's math attachments are MainActor-isolated. Parse the Markdown off the UI actor,
    // collect all formula strings first, reuse cached formula attachments, and resolve only
    // uncached formulas in a single MainActor batch.
    // Pandoc/GFM delimiter rules prevent currency pairs ("$10 and $20", "$10+$20") from
    // false-triggering math mode and knocking the block out of DirectMarkdownBlocksView.
    private static func expandMath(in base: AttributedString) async throws -> (AttributedString, Bool) {
        let math = #/(?s:\$\$.+?\$\$)|\$(?!\$|\s)(?:\\\$|[^$\n\s])\$(?!\d)|\$(?!\$|\s)(?:\\\$|[^$\n])*?(?:\\\$|[^$\n\s])\$(?!\d)/#
        var uniqueFormulas: [String] = []
        var seenFormulas = Set<String>()
        var matchedRunRanges: [Int: [Range<String.Index>]] = [:]

        for (runIndex, run) in base.runs.enumerated() {
            try Task.checkCancellation()
            let code = run.presentationIntent?.components.contains {
                if case .codeBlock = $0.kind { true } else { false }
            } ?? false
            let slice = base[run.range]
            guard !code, run.inlinePresentationIntent?.contains(.code) != true, slice.characters.contains("$") else {
                continue
            }
            let text = String(slice.characters)
            let matches = text.matches(of: math)
            guard !matches.isEmpty else { continue }
            var ranges: [Range<String.Index>] = []
            ranges.reserveCapacity(matches.count)
            for match in matches {
                ranges.append(match.range)
                let formula = String(text[match.range])
                if seenFormulas.insert(formula).inserted {
                    uniqueFormulas.append(formula)
                }
            }
            matchedRunRanges[runIndex] = ranges
        }

        guard !uniqueFormulas.isEmpty else { return (base, false) }

        let formulasSnapshot = uniqueFormulas
        let cacheLookup: (rendered: [String: AttributedString], missing: [String]) = shared.state.withLock { st in
            var found: [String: AttributedString] = Dictionary(minimumCapacity: formulasSnapshot.count)
            var missing: [String] = []
            for formula in formulasSnapshot {
                if let cached = st.mathFormulaCache.get(formula) {
                    found[formula] = cached
                } else {
                    missing.append(formula)
                }
            }
            return (found, missing)
        }
        var renderedFormulas = cacheLookup.rendered
        let missingFormulas = cacheLookup.missing

        if !missingFormulas.isEmpty {
            try Task.checkCancellation()
            let toRender = missingFormulas
            let newlyRendered: [String: AttributedString] = try await MainActor.run {
                let parser = AttributedStringMarkdownParser.markdown(syntaxExtensions: [.math])
                var rendered: [String: AttributedString] = Dictionary(minimumCapacity: toRender.count)
                for formula in toRender {
                    rendered[formula] = try parser.attributedString(for: formula)
                }
                return rendered
            }
            shared.state.withLock { st in
                for (formula, attr) in newlyRendered {
                    st.mathFormulaCache.set(formula, value: attr, cost: max(128, formula.utf8.count * 8))
                }
            }
            for (formula, attr) in newlyRendered {
                renderedFormulas[formula] = attr
            }
        }

        var output = AttributedString()
        for (runIndex, run) in base.runs.enumerated() {
            try Task.checkCancellation()
            let slice = base[run.range]
            guard let ranges = matchedRunRanges[runIndex] else {
                output.append(slice)
                continue
            }
            let text = String(slice.characters)
            var start = text.startIndex
            for range in ranges {
                if start < range.lowerBound {
                    output.append(AttributedString(String(text[start..<range.lowerBound]), attributes: run.attributes))
                }
                let formula = String(text[range])
                if var attachment = renderedFormulas[formula] {
                    attachment.mergeAttributes(run.attributes, mergePolicy: .keepNew)
                    output.append(attachment)
                } else {
                    output.append(AttributedString(formula, attributes: run.attributes))
                }
                start = range.upperBound
            }
            if start < text.endIndex {
                output.append(AttributedString(String(text[start...]), attributes: run.attributes))
            }
        }
        return (output, true)
    }

    private struct CallerGateState<T: Sendable> {
        var resumed = false
        var cont: CheckedContinuation<T, Error>?
    }

    private static func awaitWithCallerCancellation<T: Sendable>(_ task: Task<T, Error>) async throws -> T {
        try Task.checkCancellation()
        let gate = OSAllocatedUnfairLock(initialState: CallerGateState<T>())
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (continuation: CheckedContinuation<T, Error>) in
                let alreadyCancelled = gate.withLock { st -> Bool in
                    if st.resumed { return true }
                    st.cont = continuation
                    return false
                }
                if alreadyCancelled {
                    continuation.resume(throwing: CancellationError())
                    return
                }
                Task.detached(priority: .userInitiated) {
                    let result = await task.result
                    let cont = gate.withLock { st -> CheckedContinuation<T, Error>? in
                        guard !st.resumed else { return nil }
                        st.resumed = true
                        let c = st.cont
                        st.cont = nil
                        return c
                    }
                    cont?.resume(with: result)
                }
            }
        } onCancel: {
            let cont = gate.withLock { st -> CheckedContinuation<T, Error>? in
                guard !st.resumed else { return nil }
                st.resumed = true
                let c = st.cont
                st.cont = nil
                return c
            }
            cont?.resume(throwing: CancellationError())
        }
    }

    private static func wait(for task: Task<Void, Never>, timeout: Duration?) async {
        guard !Task.isCancelled else { return }
        struct WaitState {
            var resumed = false
            var cont: CheckedContinuation<Void, Never>?
            var timer: Task<Void, Never>?
        }
        let gate = OSAllocatedUnfairLock(initialState: WaitState())
        let resumeOnce: @Sendable () -> Void = {
            let (cont, timer) = gate.withLock { st -> (CheckedContinuation<Void, Never>?, Task<Void, Never>?) in
                guard !st.resumed else { return (nil, nil) }
                st.resumed = true
                let c = st.cont
                let t = st.timer
                st.cont = nil
                st.timer = nil
                return (c, t)
            }
            timer?.cancel()
            cont?.resume()
        }
        await withTaskCancellationHandler {
            await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
                let alreadyDone = gate.withLock { st -> Bool in
                    if st.resumed { return true }
                    st.cont = continuation
                    if let timeout {
                        st.timer = Task.detached(priority: .userInitiated) {
                            try? await Task.sleep(for: timeout)
                            resumeOnce()
                        }
                    }
                    return false
                }
                if alreadyDone {
                    continuation.resume()
                    return
                }
                Task.detached(priority: .userInitiated) {
                    await task.value
                    resumeOnce()
                }
            }
        } onCancel: {
            resumeOnce()
        }
    }
}

private enum DirectMarkdownBuilder {
    private static let headingScales: [CGFloat] = [1.24, 1.14, 1.06, 1.0, 0.95, 0.92]

    static func extract(from attributedString: AttributedString, includeUserVariant: Bool = true) -> [DirectMarkdownNode]? {
        guard !attributedString.runs.isEmpty else { return nil }
        for run in attributedString.runs {
            if run.imageURL != nil || run.textual.attachment != nil {
                return nil
            }
        }
        let fullSlice = attributedString[attributedString.startIndex..<attributedString.endIndex]
        return extractBlocks(in: fullSlice, parent: nil, listDepth: 0, includeUserVariant: includeUserVariant)
    }

    fileprivate static func blockIntent(
        in presentationIntent: PresentationIntent?,
        before parent: PresentationIntent.IntentType?
    ) -> PresentationIntent.IntentType? {
        guard let components = presentationIntent?.components, !components.isEmpty else {
            return nil
        }
        guard let parent else {
            return components.last
        }
        guard let idx = components.firstIndex(of: parent), idx > components.startIndex else {
            return nil
        }
        return components[components.index(before: idx)]
    }

    fileprivate static func splitBlockRuns(
        in content: AttributedSubstring,
        parent: PresentationIntent.IntentType?
    ) -> [(intent: PresentationIntent.IntentType?, range: Range<AttributedString.Index>)] {
        let runs = content.runs
        guard !runs.isEmpty else { return [] }
        var boundaries: [(index: AttributedString.Runs.Index, intent: PresentationIntent.IntentType?)] = []
        var lastIntent: PresentationIntent.IntentType?
        for index in runs.indices {
            let current = blockIntent(in: runs[index].presentationIntent, before: parent)
            if boundaries.isEmpty || current != lastIntent {
                boundaries.append((index, current))
                lastIntent = current
            }
        }
        var out: [(PresentationIntent.IntentType?, Range<AttributedString.Index>)] = []
        out.reserveCapacity(boundaries.count)
        for pos in boundaries.indices {
            let startRunIdx = boundaries[pos].index
            let nextRunIdx = (pos + 1 < boundaries.count) ? boundaries[pos + 1].index : runs.endIndex
            let endRunIdx = runs.index(before: nextRunIdx)
            out.append((boundaries[pos].intent, runs[startRunIdx].range.lowerBound..<runs[endRunIdx].range.upperBound))
        }
        return out
    }

    private static func extractBlocks(
        in content: AttributedSubstring,
        parent: PresentationIntent.IntentType?,
        listDepth: Int,
        includeUserVariant: Bool
    ) -> [DirectMarkdownNode]? {
        let groups = splitBlockRuns(in: content, parent: parent)
        var nodes: [DirectMarkdownNode] = []
        nodes.reserveCapacity(groups.count)

        for (intent, range) in groups {
            let slice = content[range]
            switch intent?.kind {
            case .paragraph, nil:
                let pair = styleInlinePair(slice, baseSize: 15, baseWeight: .regular, includeUserVariant: includeUserVariant)
                nodes.append(.paragraph(assistant: pair.assistant, user: pair.user))

            case .header(let level):
                let idx = max(0, min(level - 1, headingScales.count - 1))
                let size = 15 * headingScales[idx]
                let pair = styleInlinePair(slice, baseSize: size, baseWeight: .semibold, includeUserVariant: includeUserVariant)
                nodes.append(.heading(level: level, assistant: pair.assistant, user: pair.user))

            case .codeBlock(let languageHint):
                var code = String(slice.characters)
                if code.hasSuffix("\n") {
                    code.removeLast()
                }
                let lang = (languageHint ?? "").trimmedFast
                nodes.append(.codeBlock(language: lang.isEmpty ? "code" : lang, code: code))

            case .blockQuote:
                guard let children = extractBlocks(in: slice, parent: intent, listDepth: listDepth, includeUserVariant: includeUserVariant) else {
                    return nil
                }
                if !children.isEmpty {
                    nodes.append(.blockQuote(children))
                }

            case .unorderedList:
                let itemGroups = splitBlockRuns(in: slice, parent: intent)
                var items: [[DirectMarkdownNode]] = []
                items.reserveCapacity(itemGroups.count)
                for (itemIntent, itemRange) in itemGroups {
                    guard let itemBlocks = extractBlocks(in: slice[itemRange], parent: itemIntent, listDepth: listDepth + 1, includeUserVariant: includeUserVariant) else {
                        return nil
                    }
                    if !itemBlocks.isEmpty {
                        items.append(itemBlocks)
                    }
                }
                if !items.isEmpty {
                    nodes.append(.unorderedList(depth: listDepth, items: items))
                }

            case .orderedList:
                let itemGroups = splitBlockRuns(in: slice, parent: intent)
                var items: [DirectMarkdownNode.OrderedItem] = []
                items.reserveCapacity(itemGroups.count)
                for (itemIntent, itemRange) in itemGroups {
                    let ordinal: Int = {
                        if case .listItem(let ord) = itemIntent?.kind { return ord }
                        return items.count + 1
                    }()
                    guard let itemBlocks = extractBlocks(in: slice[itemRange], parent: itemIntent, listDepth: listDepth + 1, includeUserVariant: includeUserVariant) else {
                        return nil
                    }
                    if !itemBlocks.isEmpty {
                        items.append(.init(ordinal: ordinal, blocks: itemBlocks))
                    }
                }
                if !items.isEmpty {
                    nodes.append(.orderedList(items: items))
                }

            case .table(let columns):
                guard let assistantTable = InlineMarkdownBuilder.buildTableData(
                    from: slice,
                    tableIntent: intent,
                    columns: columns,
                    isUserBubble: false,
                    textColor: InlineMarkdownBuilder.assistantPrimaryColor,
                    foregroundTag: "p",
                    includeFlattened: false
                ) else {
                    return nil
                }
                let userTable: MarkdownTableData
                if includeUserVariant,
                   let builtUser = InlineMarkdownBuilder.buildTableData(
                       from: slice,
                       tableIntent: intent,
                       columns: columns,
                       isUserBubble: true,
                       textColor: InlineMarkdownBuilder.userPrimaryColor,
                       foregroundTag: "u",
                       includeFlattened: false
                   ) {
                    userTable = builtUser
                } else {
                    userTable = assistantTable
                }
                nodes.append(.table(assistant: assistantTable, user: userTable))

            case .thematicBreak:
                nodes.append(.thematicBreak)

            default:
                return nil
            }
        }
        return nodes
    }

    private static func styleInlinePair(
        _ slice: AttributedSubstring,
        baseSize: CGFloat,
        baseWeight: Font.Weight,
        includeUserVariant: Bool
    ) -> (assistant: AttributedString, user: AttributedString) {
        let base = AttributedString(slice)
        let assistant = applyInlineStyle(to: base, baseSize: baseSize, baseWeight: baseWeight, isUserBubble: false)
        guard includeUserVariant else {
            return (assistant, assistant)
        }
        var hasCodeOrLink = false
        for run in base.runs {
            if run.link != nil || run.inlinePresentationIntent?.contains(.code) == true {
                hasCodeOrLink = true
                break
            }
        }
        let user = hasCodeOrLink
            ? applyInlineStyle(to: base, baseSize: baseSize, baseWeight: baseWeight, isUserBubble: true)
            : assistant
        return (assistant, user)
    }

    private static func applyInlineStyle(
        to input: AttributedString,
        baseSize: CGFloat,
        baseWeight: Font.Weight,
        isUserBubble: Bool
    ) -> AttributedString {
        var output = input
        for run in input.runs {
            var attrs = run.attributes
            var size = baseSize
            var weight = baseWeight
            var isMonospaced = false
            var isItalic = false

            if let intent = run.inlinePresentationIntent {
                if intent.contains(.code) {
                    size = baseSize * 0.88
                    isMonospaced = true
                    attrs.backgroundColor = isUserBubble ? LeverTheme.userBubbleCodeBg : Color.primary.opacity(0.08)
                }
                if intent.contains(.stronglyEmphasized) {
                    weight = .semibold
                }
                if intent.contains(.emphasized) {
                    isItalic = true
                }
                if intent.contains(.strikethrough) {
                    attrs.strikethroughStyle = .single
                }
            }

            var font = Font.system(size: size, weight: weight, design: isMonospaced ? .monospaced : .default)
            if isItalic {
                font = font.italic()
            }
            attrs.font = font

            if run.link != nil {
                attrs.foregroundColor = isUserBubble ? LeverTheme.userBubbleLink : LeverTheme.syncBlue
                attrs.underlineStyle = .none
            }

            attrs.presentationIntent = nil
            attrs.inlinePresentationIntent = nil
            output[run.range].setAttributes(attrs)
        }
        return output
    }
}

/// Crisp monochrome wrap-text icon matching Desktop's Lucide `WrapText` glyph.
struct CodeBlockWrapIcon: Shape {
    func path(in rect: CGRect) -> Path {
        let sx = rect.width / 24.0
        let sy = rect.height / 24.0
        func pt(_ x: CGFloat, _ y: CGFloat) -> CGPoint {
            CGPoint(x: rect.minX + x * sx, y: rect.minY + y * sy)
        }
        var p = Path()
        p.move(to: pt(3, 5))
        p.addLine(to: pt(21, 5))

        p.move(to: pt(3, 12))
        p.addLine(to: pt(17.5, 12))
        p.addArc(
            center: pt(17.5, 15.5),
            radius: 3.5 * min(sx, sy),
            startAngle: .degrees(-90),
            endAngle: .degrees(90),
            clockwise: false
        )
        p.addLine(to: pt(13, 19))

        p.move(to: pt(16, 16))
        p.addLine(to: pt(13, 19))
        p.addLine(to: pt(16, 22))

        p.move(to: pt(3, 19))
        p.addLine(to: pt(9, 19))
        return p
    }
}

struct CodeBlockWrapToggleButton: View {
    @Binding var isWrapped: Bool
    var onBeforeToggle: (() -> Void)? = nil

    var body: some View {
        Button {
            Haptics.light()
            onBeforeToggle?()
            isWrapped.toggle()
        } label: {
            HStack(spacing: 3.5) {
                CodeBlockWrapIcon()
                    .stroke(style: StrokeStyle(lineWidth: 1.35, lineCap: .round, lineJoin: .round))
                    .frame(width: 11.5, height: 11.5)
                Text(L("换行", "Wrap"))
                    .font(.system(size: 11, weight: isWrapped ? .semibold : .medium))
                    .lineLimit(1)
            }
            .foregroundStyle(isWrapped ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
            .padding(.horizontal, 6)
            .padding(.vertical, 2.5)
            .background(
                RoundedRectangle(cornerRadius: 5, style: .continuous)
                    .fill(isWrapped ? LeverTheme.glassControlFill : .clear)
            )
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .fixedSize()
        .accessibilityLabel(isWrapped ? L("关闭自动换行", "Disable word wrap") : L("开启自动换行", "Enable word wrap"))
        .accessibilityValue(isWrapped ? L("已开启", "On") : L("已关闭", "Off"))
        .accessibilityAddTraits(isWrapped ? [.isButton, .isSelected] : .isButton)
    }
}

private struct CodeBlockHeaderBar: View {
    let language: String
    @Binding var wrapLines: Bool
    let copied: Bool
    var onBeforeWrapToggle: (() -> Void)? = nil
    let onCopy: () -> Void

    var body: some View {
        HStack(spacing: 6) {
            Text(language)
                .font(.system(size: 11, weight: .medium, design: .monospaced))
                .foregroundStyle(LeverTheme.inkTertiary)
                .lineLimit(1)
                .truncationMode(.tail)
            Spacer(minLength: 4)
            CodeBlockWrapToggleButton(
                isWrapped: $wrapLines,
                onBeforeToggle: onBeforeWrapToggle
            )
            Button(action: onCopy) {
                HStack(spacing: 4) {
                    Image(systemName: copied ? "checkmark" : "doc.on.doc")
                        .font(.system(size: 10.5, weight: .medium))
                    Text(copied ? L("已复制", "Copied") : L("复制", "Copy"))
                        .font(.system(size: 11, weight: .medium))
                        .lineLimit(1)
                }
                .foregroundStyle(copied ? LeverTheme.runningEmerald : LeverTheme.inkSecondary)
                .padding(.vertical, 2.5)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .fixedSize()
        }
        .padding(.horizontal, 11)
        .padding(.vertical, 5)
        .background(LeverTheme.surfacePill.opacity(0.68))
    }
}

private struct DirectCodeBlockCard: View, Equatable {
    let language: String
    let code: String
    let isUserBubble: Bool
    var allowInlineSelection: Bool = false
    var prebuiltCodeKey: String? = nil
    var prebuiltAttributedCode: SendableAttributedString? = nil
    @Environment(\.leverTimelineBeginInlineResize) private var beginInlineResize
    @State private var copied = false
    @State private var wrapLines = false

    static func == (lhs: DirectCodeBlockCard, rhs: DirectCodeBlockCard) -> Bool {
        lhs.language == rhs.language
            && lhs.code == rhs.code
            && lhs.isUserBubble == rhs.isUserBubble
            && lhs.allowInlineSelection == rhs.allowInlineSelection
            && lhs.prebuiltCodeKey == rhs.prebuiltCodeKey
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            CodeBlockHeaderBar(
                language: language,
                wrapLines: $wrapLines,
                copied: copied,
                onBeforeWrapToggle: {
                    beginInlineResize()
                },
                onCopy: {
                    UIPasteboard.general.string = code
                    Haptics.light()
                    copied = true
                    DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) {
                        copied = false
                    }
                }
            )

            Rectangle()
                .fill(LeverTheme.hairline)
                .frame(height: 0.5)

            if wrapLines {
                codeBody(wrapped: true)
                    .frame(maxWidth: .infinity, alignment: .leading)
            } else {
                ScrollView(.horizontal, showsIndicators: false) {
                    codeBody(wrapped: false)
                }
                .fixedSize(horizontal: false, vertical: true)
                .clipped()
            }
        }
        .background(isUserBubble ? LeverTheme.surfaceElevated : LeverTheme.surfaceInset)
        .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 11, style: .continuous)
                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
        )
    }

    @ViewBuilder
    private func codeBody(wrapped: Bool) -> some View {
        if allowInlineSelection, !code.isEmpty {
            let entry: (key: String, text: NSAttributedString) = {
                if let prebuiltCodeKey, let prebuiltAttributedCode {
                    return (prebuiltCodeKey, prebuiltAttributedCode.value)
                }
                return InlineMarkdownBlockCache.shared.codeAttributed(code: code)
            }()
            InlineSelectableTextView(
                cacheKey: entry.key,
                attributedText: entry.text,
                isUserBubble: false,
                wrapsLines: wrapped,
                shrinkToFitWidth: !wrapped,
                copyWholeActionTitle: L("复制代码", "Copy Code"),
                copyWholeTextOverride: code
            )
            .padding(11)
        } else {
            Text(verbatim: code)
                .font(.system(size: 12.6, design: .monospaced))
                .lineSpacing(12.6 * 0.24)
                .foregroundStyle(LeverTheme.inkPrimary)
                .multilineTextAlignment(.leading)
                .fixedSize(horizontal: !wrapped, vertical: true)
                .frame(maxWidth: wrapped ? .infinity : nil, alignment: .leading)
                .padding(11)
        }
    }
}

/// Hierarchical unordered list bullets (`disc → circle → square`).
/// U+25AA must carry text variation selector U+FE0E so iOS does not fall back to
/// `.AppleColorEmojiUI` (21pt wide glossy emoji that breaks TextKit tab stops and
/// ignores theme foreground colors).
private enum MarkdownListBullets {
    static let symbols = ["•", "◦", "▪\u{FE0E}"]

    static func symbol(forDepth depth: Int) -> String {
        symbols[max(0, depth) % symbols.count]
    }
}

private struct DirectMarkdownBlocksView: View, Equatable {
    let blocks: [DirectMarkdownNode]
    let isUserBubble: Bool
    var compactSpacing: Bool = false

    static func == (lhs: DirectMarkdownBlocksView, rhs: DirectMarkdownBlocksView) -> Bool {
        lhs.isUserBubble == rhs.isUserBubble
            && lhs.compactSpacing == rhs.compactSpacing
            && lhs.blocks == rhs.blocks
    }

    private static let headingScales: [CGFloat] = [1.24, 1.14, 1.06, 1.0, 0.95, 0.92]

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(blocks.indices, id: \.self) { idx in
                let isFirst = (idx == 0)
                let isLast = (idx == blocks.count - 1)
                blockView(blocks[idx], isFirst: isFirst, isLast: isLast)
            }
        }
    }

    @ViewBuilder
    private func blockView(_ node: DirectMarkdownNode, isFirst: Bool, isLast: Bool) -> some View {
        switch node {
        case let .paragraph(assistant, user):
            let bottom: CGFloat = isLast ? 0 : (isUserBubble || compactSpacing ? 6 : 10)
            Text(isUserBubble ? user : assistant)
                .lineSpacing(15 * 0.28)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.bottom, bottom)

        case let .heading(level, assistant, user):
            let scaleIdx = max(0, min(level - 1, Self.headingScales.count - 1))
            let fontSize = 15 * Self.headingScales[scaleIdx]
            let top: CGFloat = isFirst ? 0 : (level <= 2 ? 12 : 8)
            let bottom: CGFloat = isLast ? 0 : 6
            Text(isUserBubble ? user : assistant)
                .lineSpacing(fontSize * 0.18)
                .fixedSize(horizontal: false, vertical: true)
                .padding(.top, top)
                .padding(.bottom, bottom)

        case let .codeBlock(language, code):
            DirectCodeBlockCard(language: language, code: code, isUserBubble: isUserBubble)
                .padding(.top, isFirst ? 0 : 4)
                .padding(.bottom, isLast ? 0 : 12)

        case let .table(assistant, user):
            NativeMarkdownTableCardView(
                table: isUserBubble ? user : assistant,
                isUserBubble: isUserBubble
            )
            .equatable()
            .padding(.top, isFirst ? 0 : 4)
            .padding(.bottom, isLast ? 0 : 12)

        case let .blockQuote(children):
            HStack(alignment: .top, spacing: 10) {
                RoundedRectangle(cornerRadius: 1.5, style: .continuous)
                    .fill(isUserBubble ? LeverTheme.userBubbleInk.opacity(0.45) : LeverTheme.hairlineStrong)
                    .frame(width: 3)
                DirectMarkdownBlocksView(blocks: children, isUserBubble: isUserBubble, compactSpacing: true)
                    .foregroundStyle(isUserBubble ? LeverTheme.userBubbleInk.opacity(0.86) : LeverTheme.inkSecondary)
            }
            .fixedSize(horizontal: false, vertical: true)
            .padding(.top, isFirst ? 0 : 2)
            .padding(.bottom, isLast ? 0 : 10)

        case let .unorderedList(depth, items):
            let bullet = MarkdownListBullets.symbol(forDepth: depth)
            VStack(alignment: .leading, spacing: 5) {
                ForEach(Array(items.enumerated()), id: \.offset) { _, itemBlocks in
                    HStack(alignment: .top, spacing: 7) {
                        Text(bullet)
                            .font(.system(size: 15))
                            .lineSpacing(15 * 0.28)
                            .frame(minWidth: 12, alignment: .center)
                        DirectMarkdownBlocksView(blocks: itemBlocks, isUserBubble: isUserBubble, compactSpacing: true)
                    }
                }
            }
            .padding(.bottom, isLast ? 0 : (isUserBubble || compactSpacing ? 6 : 10))

        case let .orderedList(items):
            let maxDigits = max(1, String(items.map(\.ordinal).max() ?? 1).count)
            let markerWidth = max(18, CGFloat(maxDigits) * 8.8 + 6)
            VStack(alignment: .leading, spacing: 5) {
                ForEach(Array(items.enumerated()), id: \.offset) { _, item in
                    HStack(alignment: .top, spacing: 7) {
                        Text("\(item.ordinal).")
                            .font(.system(size: 15).monospacedDigit())
                            .lineSpacing(15 * 0.28)
                            .frame(width: markerWidth, alignment: .trailing)
                        DirectMarkdownBlocksView(blocks: item.blocks, isUserBubble: isUserBubble, compactSpacing: true)
                    }
                }
            }
            .padding(.bottom, isLast ? 0 : (isUserBubble || compactSpacing ? 6 : 10))

        case .thematicBreak:
            Rectangle()
                .fill(isUserBubble ? LeverTheme.userBubbleTableDivider : LeverTheme.hairline)
                .frame(height: 1)
                .padding(.vertical, isLast ? 4 : 10)
        }
    }
}

/// Single-flight latest-wins coordinator for streaming Markdown blocks.
/// Ensures at most ONE background parse runs per active streaming tail at a time,
/// skips obsolete intermediate snapshots, never starves when a parse exceeds delta cadence,
/// and cancels immediately on unmount.
@MainActor
private final class StreamingMarkdownCoordinator {
    private var latestText: String = ""
    private var lastDeliveredText: String = ""
    private var worker: Task<Void, Never>?

    func submit(text: String, isUserBubble: Bool, onResult: @escaping @MainActor (PreparedMarkdown) -> Void) {
        latestText = text
        guard text != lastDeliveredText else { return }
        guard worker == nil else { return }
        worker = Task { [weak self] in
            while let self, !Task.isCancelled {
                let target = self.latestText
                if target == self.lastDeliveredText {
                    break
                }
                if let hit = CachedMarkdownParser.shared.cachedStreaming(for: target),
                   (!isUserBubble || hit.hasUserVariant) {
                    self.lastDeliveredText = target
                    onResult(hit)
                    continue
                }
                let parseTask = Task.detached(priority: .userInitiated) {
                    try? await CachedMarkdownParser.shared.parseStreamingDirect(target, includeUserVariant: isUserBubble)
                }
                let parsed: PreparedMarkdown? = await withTaskCancellationHandler {
                    await parseTask.value
                } onCancel: {
                    parseTask.cancel()
                }
                guard !Task.isCancelled else { break }
                if let parsed {
                    self.lastDeliveredText = target
                    onResult(parsed)
                } else {
                    break
                }
            }
            self?.worker = nil
        }
    }

    func cancel() {
        worker?.cancel()
        worker = nil
    }
}

/// Equatable single-block wrapper so completed prefix blocks inside a streaming message
/// never re-evaluate or re-parse while the tail block grows.
private struct SplitMarkdownBlockView: View, Equatable {
    let text: String
    let streaming: Bool
    let isUserBubble: Bool
    let foreground: Color?
    let allowInlineSelection: Bool
    let forceStructuredText: Bool

    static func == (lhs: SplitMarkdownBlockView, rhs: SplitMarkdownBlockView) -> Bool {
        lhs.streaming == rhs.streaming
            && lhs.isUserBubble == rhs.isUserBubble
            && lhs.foreground == rhs.foreground
            && lhs.allowInlineSelection == rhs.allowInlineSelection
            && lhs.forceStructuredText == rhs.forceStructuredText
            && lhs.text == rhs.text
    }

    var body: some View {
        SingleChunkMarkdownView(
            text: text,
            streaming: streaming,
            isUserBubble: isUserBubble,
            foreground: foreground,
            allowInlineSelection: allowInlineSelection,
            forceStructuredText: forceStructuredText
        )
    }
}

struct LeverMarkdown: View, Equatable {
    let text: String
    let streaming: Bool
    var isUserBubble: Bool = false
    var foreground: Color? = nil
    var allowInlineSelection: Bool = true
    var forceStructuredText: Bool = false
    @State private var retainSplitLayout = false

    static func == (lhs: LeverMarkdown, rhs: LeverMarkdown) -> Bool {
        lhs.streaming == rhs.streaming
            && lhs.isUserBubble == rhs.isUserBubble
            && lhs.foreground == rhs.foreground
            && lhs.allowInlineSelection == rhs.allowInlineSelection
            && lhs.forceStructuredText == rhs.forceStructuredText
            && lhs.text == rhs.text
    }

    var body: some View {
        let canMergeCompleted = !streaming
            && retainSplitLayout
            && allowInlineSelection
            && CachedMarkdownParser.shared.cached(text, forUserBubble: isUserBubble) != nil
        let shouldSplit = !forceStructuredText
            && !isUserBubble
            && (streaming || (retainSplitLayout && !canMergeCompleted))
        Group {
            if shouldSplit {
                let split = StreamingMarkdownBlockSplitter.split(text)
                if !split.stable.isEmpty {
                    VStack(alignment: .leading, spacing: 10) {
                        ForEach(split.stable.indices, id: \.self) { idx in
                            SplitMarkdownBlockView(
                                text: split.stable[idx],
                                streaming: false,
                                isUserBubble: isUserBubble,
                                foreground: foreground,
                                allowInlineSelection: false,
                                forceStructuredText: false
                            )
                            .equatable()
                        }
                        if !split.tail.isEmpty {
                            SplitMarkdownBlockView(
                                text: split.tail,
                                streaming: streaming,
                                isUserBubble: isUserBubble,
                                foreground: foreground,
                                allowInlineSelection: false,
                                forceStructuredText: false
                            )
                            .equatable()
                            .id("tail-\(split.stable.count)")
                        }
                    }
                    .onAppear {
                        if streaming && !retainSplitLayout {
                            retainSplitLayout = true
                        }
                    }
                } else {
                    SingleChunkMarkdownView(
                        text: text,
                        streaming: streaming,
                        isUserBubble: isUserBubble,
                        foreground: foreground,
                        allowInlineSelection: allowInlineSelection && !streaming,
                        forceStructuredText: forceStructuredText
                    )
                }
            } else {
                SingleChunkMarkdownView(
                    text: text,
                    streaming: streaming,
                    isUserBubble: isUserBubble,
                    foreground: foreground,
                    allowInlineSelection: allowInlineSelection && !streaming,
                    forceStructuredText: forceStructuredText
                )
            }
        }
        .onChange(of: streaming) { oldVal, newVal in
            if oldVal && !newVal && !isUserBubble && !forceStructuredText {
                if CachedMarkdownParser.shared.cached(text, forUserBubble: isUserBubble) != nil {
                    retainSplitLayout = false
                } else {
                    retainSplitLayout = true
                }
            } else if newVal && !isUserBubble && !forceStructuredText && !retainSplitLayout {
                retainSplitLayout = true
            }
        }
        .task(id: (!streaming && retainSplitLayout && allowInlineSelection) ? text : nil) {
            guard !streaming && retainSplitLayout && allowInlineSelection else { return }
            if CachedMarkdownParser.shared.cached(text, forUserBubble: isUserBubble) != nil {
                retainSplitLayout = false
                return
            }
            if (try? await CachedMarkdownParser.shared.prepareFinal(text, cacheFinal: true)) != nil,
               !Task.isCancelled {
                retainSplitLayout = false
            }
        }
    }
}

private struct SingleChunkMarkdownView: View {
    let text: String
    let streaming: Bool
    var isUserBubble: Bool = false
    var foreground: Color? = nil
    var allowInlineSelection: Bool = true
    var forceStructuredText: Bool = false
    @State private var prepared: PreparedMarkdown?
    @State private var streamCoordinator = StreamingMarkdownCoordinator()
    @Environment(\.leverMarkdownMedia) private var media
    private static let emptyEmojiLoader = MarkdownMediaLoader()
    private struct FinalInput: Hashable {
        let text: String
        let streaming: Bool
        let isUserBubble: Bool
        let allowInlineSelection: Bool
    }

    init(
        text: String,
        streaming: Bool,
        isUserBubble: Bool = false,
        foreground: Color? = nil,
        allowInlineSelection: Bool = true,
        forceStructuredText: Bool = false
    ) {
        self.text = text
        self.streaming = streaming
        self.isUserBubble = isUserBubble
        self.foreground = foreground
        self.allowInlineSelection = allowInlineSelection
        self.forceStructuredText = forceStructuredText
        if let hit = Self.cachedPrepared(
            text: text,
            streaming: streaming,
            isUserBubble: isUserBubble,
            allowInlineSelection: allowInlineSelection
        ) {
            _prepared = State(initialValue: hit)
        }
    }

    private static func cachedPrepared(
        text: String,
        streaming: Bool,
        isUserBubble: Bool,
        allowInlineSelection: Bool
    ) -> PreparedMarkdown? {
        if streaming || !allowInlineSelection {
            if let hit = CachedMarkdownParser.shared.cachedStreaming(for: text),
               (!isUserBubble || hit.hasUserVariant) {
                return hit
            }
            return nil
        }
        return CachedMarkdownParser.shared.cached(text, forUserBubble: isUserBubble)
    }

    private var activePrepared: PreparedMarkdown? {
        if let prepared, prepared.source == text, (!isUserBubble || prepared.hasUserVariant) {
            return prepared
        }
        if let hit = Self.cachedPrepared(
            text: text,
            streaming: streaming,
            isUserBubble: isUserBubble,
            allowInlineSelection: allowInlineSelection
        ) {
            return hit
        }
        return prepared
    }

    private var resolvedForeground: Color {
        foreground ?? (isUserBubble ? LeverTheme.userBubbleInk : LeverTheme.inkPrimary)
    }

    var body: some View {
        let current = activePrepared
        Group {
            if let current {
                if !streaming && allowInlineSelection && !forceStructuredText {
                    let resolved = InlineMarkdownBlockCache.shared.resolveBlocks(
                        for: current,
                        isUserBubble: isUserBubble,
                        foreground: resolvedForeground
                    )
                    if !resolved.blocks.isEmpty {
                        InlineSelectableMarkdownBlocksView(
                            contentKey: resolved.key,
                            blocks: resolved.blocks,
                            isUserBubble: isUserBubble,
                            foreground: resolvedForeground,
                            compactSpacing: false,
                            theme: Self.theme,
                            media: media,
                            emptyEmojiLoader: Self.emptyEmojiLoader
                        )
                        .equatable()
                    } else {
                        fallbackRawText
                    }
                } else if !forceStructuredText, let directBlocks = current.directBlocks, !directBlocks.isEmpty {
                    DirectMarkdownBlocksView(blocks: directBlocks, isUserBubble: isUserBubble)
                        .equatable()
                        .modifier(StreamingFallbackEditMenuModifier(text: text, isUserBubble: isUserBubble, isStreaming: streaming))
                } else {
                    StructuredText(current.source, parser: current)
                        .textual.imageAttachmentLoader(media)
                        .textual.emojiAttachmentLoader(Self.emptyEmojiLoader)
                        .textual.highlighterTheme(Self.theme)
                        .fixedSize(horizontal: false, vertical: true)
                        .modifier(StreamingFallbackEditMenuModifier(text: text, isUserBubble: isUserBubble, isStreaming: streaming))
                }
            } else {
                fallbackRawText
            }
        }
        .onChange(of: text, initial: true) { _, newText in
            guard streaming else { return }
            if let hit = Self.cachedPrepared(
                text: newText,
                streaming: true,
                isUserBubble: isUserBubble,
                allowInlineSelection: false
            ) {
                if prepared?.source != hit.source {
                    prepared = hit
                }
                return
            }
            streamCoordinator.submit(text: newText, isUserBubble: isUserBubble) { result in
                prepared = result
            }
        }
        .task(id: streaming ? nil : FinalInput(text: text, streaming: false, isUserBubble: isUserBubble, allowInlineSelection: allowInlineSelection)) {
            guard !streaming else { return }
            streamCoordinator.cancel()
            if let hit = Self.cachedPrepared(
                text: text,
                streaming: false,
                isUserBubble: isUserBubble,
                allowInlineSelection: allowInlineSelection
            ) {
                if prepared?.source != hit.source {
                    prepared = hit
                }
                return
            }
            let result: PreparedMarkdown?
            if allowInlineSelection {
                result = try? await CachedMarkdownParser.shared.prepareFinal(text, cacheFinal: true)
            } else {
                result = try? await CachedMarkdownParser.shared.parseStreamingDirect(
                    text,
                    normalize: false,
                    includeUserVariant: isUserBubble
                )
            }
            if !Task.isCancelled, let result { prepared = result }
        }
        .onDisappear {
            streamCoordinator.cancel()
        }
    }

    @ViewBuilder
    private var fallbackRawText: some View {
        Text(verbatim: text)
            .lineSpacing(15 * 0.28)
            .fixedSize(horizontal: false, vertical: true)
            .modifier(StreamingFallbackEditMenuModifier(text: text, isUserBubble: isUserBubble, isStreaming: streaming))
    }

    private static let theme = StructuredText.HighlighterTheme(
        foregroundColor: .init(LeverTheme.inkPrimary), backgroundColor: .init(Color(uiColor: .secondarySystemBackground)),
        tokenProperties: [
            .keyword: AnyTextProperty(.fontWeight(.semibold)),
            .comment: AnyTextProperty(.foregroundColor(.secondary)),
            "inserted": AnyTextProperty(.foregroundColor(Color(uiColor: .systemGreen))),
            "deleted": AnyTextProperty(.foregroundColor(Color(uiColor: .systemRed)))
        ])
}

// MARK: - Top-Level Mermaid & Inline HTML Segment Splitter

enum MarkdownSegment: Identifiable, Equatable {
    case markdown(id: Int, text: String)
    case mermaid(id: Int, code: String, isIncomplete: Bool)
    case htmlStandalone(id: Int, link: InlineHTMLPreviewLink, listPrefix: String?, indentLevel: Int)
    case htmlBlock(id: Int, markdown: String, links: [InlineHTMLPreviewLink], indentLevel: Int)

    var id: Int {
        switch self {
        case .markdown(let id, _),
             .mermaid(let id, _, _),
             .htmlStandalone(let id, _, _, _),
             .htmlBlock(let id, _, _, _):
            return id
        }
    }
}

enum MarkdownRenderExtractor {
    static func processedText(text: String, citations: [Citation]?, streaming: Bool) -> String {
        let trimmedInput = text.trimmedFast
        guard !trimmedInput.isEmpty else { return "" }
        let processed = ChatCitationProcessor.process(
            text: trimmedInput,
            citations: citations,
            streaming: streaming
        )
        return processed.trimmedFast
    }

    static func segments(fromProcessed processed: String) -> [MarkdownSegment] {
        guard !processed.isEmpty else { return [] }
        return MarkdownSegmentSplitter.split(processed)
    }

    /// Extracts exact cache-key-aligned markdown chunks (after citation processing, Mermaid & HTML splitting)
    /// for a prioritized sequence of `ArchiveRecord` runs so prewarming always hits `LeverMarkdown`.
    static func prewarmBatches(from records: [ArchiveRecord]) -> (final: [String], streaming: [String]) {
        var finalChunks: [String] = []
        var streamingChunks: [String] = []
        var seenFinal = Set<String>()
        var seenStreaming = Set<String>()

        func appendChunks(text: String, citations: [Citation]?, streaming: Bool) {
            let processed = processedText(text: text, citations: citations, streaming: streaming)
            guard !processed.isEmpty else { return }
            for segment in segments(fromProcessed: processed) {
                let chunk: String
                switch segment {
                case .markdown(_, let text):
                    chunk = text
                case .htmlBlock(_, let markdown, _, _):
                    chunk = markdown
                case .mermaid, .htmlStandalone:
                    continue
                }
                guard !chunk.isEmpty else { continue }
                if streaming {
                    if seenStreaming.insert(chunk).inserted {
                        streamingChunks.append(chunk)
                    }
                } else {
                    if seenFinal.insert(chunk).inserted {
                        finalChunks.append(chunk)
                    }
                }
            }
        }

        for run in records where run.kind == "run" && run.superseded != true {
            let isActive = isActiveRunStatus(run.status)
            let contentItems = (run.items ?? []).filter {
                ($0.kind == "text" || $0.kind == "user")
                    && (!$0.displayText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || !$0.displayAttachments.isEmpty)
            }
            let lastItemId = contentItems.last?.id

            for item in contentItems.reversed() {
                let raw = item.displayText
                guard !raw.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { continue }
                if item.kind == "user" {
                    appendChunks(text: raw, citations: nil, streaming: false)
                } else {
                    let itemStreaming = isActive && item.id == lastItemId
                    appendChunks(text: raw, citations: item.citations, streaming: itemStreaming)
                }
            }

            if (run.delegationReceipts ?? []).isEmpty,
               let prompt = run.text,
               !prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                appendChunks(text: prompt, citations: nil, streaming: false)
            }
        }

        return (finalChunks, streamingChunks)
    }
}

private enum MarkdownSegmentSplitter {
    private static let splitCache = OSAllocatedUnfairLock(
        initialState: BoundedLRUCache<[MarkdownSegment]>(countLimit: 64, totalCostLimit: 2 * 1024 * 1024)
    )

    static func clearCache() {
        splitCache.withLock { $0.removeAll() }
    }

    static func split(_ source: String) -> [MarkdownSegment] {
        let hasFence = source.contains("```") || source.contains("~~~")
        let hasMermaid = hasFence && source.range(of: "mermaid", options: .caseInsensitive) != nil
        let hasHTML = source.range(of: ".htm", options: .caseInsensitive) != nil
        // Fast path: 99% of messages contain neither mermaid fences nor HTML links.
        guard hasMermaid || hasHTML else {
            return [.markdown(id: 0, text: source)]
        }

        let cacheKey = "\(source.utf8.count)|\(MarkdownFastHash.fnv1a64(source))"
        if let hit = splitCache.withLock({ $0.get(cacheKey) }) {
            return hit
        }

        let result = computeSplit(source, hasMermaid: hasMermaid)
        splitCache.withLock { $0.set(cacheKey, value: result, cost: max(128, source.utf8.count)) }
        return result
    }

    private static func computeSplit(_ source: String, hasMermaid: Bool) -> [MarkdownSegment] {

        let normalized = source.replacingOccurrences(of: "\r\n", with: "\n")
        var segments: [MarkdownSegment] = []
        var nextID = 0

        if hasMermaid {
            let lines = normalized.components(separatedBy: "\n")
            var mdBuffer: [String] = []
            var mermaidBuffer: [String] = []
            var activeFenceChar: Character? = nil
            var activeFenceLen = 0
            var inMermaid = false

            func flushMarkdown() {
                let text = mdBuffer.joined(separator: "\n").trimmingCharacters(in: .whitespacesAndNewlines)
                mdBuffer.removeAll(keepingCapacity: true)
                if !text.isEmpty {
                    appendTextChunk(text, into: &segments, nextID: &nextID)
                }
            }

            for line in lines {
                if let openChar = activeFenceChar {
                    if isClosingFence(line, char: openChar, minCount: activeFenceLen) {
                        if inMermaid {
                            let code = mermaidBuffer.joined(separator: "\n")
                            mermaidBuffer.removeAll(keepingCapacity: true)
                            segments.append(.mermaid(id: nextID, code: code, isIncomplete: false))
                            nextID += 1
                        } else {
                            mdBuffer.append(line)
                        }
                        activeFenceChar = nil
                        activeFenceLen = 0
                        inMermaid = false
                    } else {
                        if inMermaid {
                            mermaidBuffer.append(line)
                        } else {
                            mdBuffer.append(line)
                        }
                    }
                } else if let opened = parseOpeningFence(line) {
                    activeFenceChar = opened.char
                    activeFenceLen = opened.count
                    if opened.language == "mermaid" {
                        flushMarkdown()
                        inMermaid = true
                    } else {
                        inMermaid = false
                        mdBuffer.append(line)
                    }
                } else {
                    mdBuffer.append(line)
                }
            }

            if inMermaid {
                let code = mermaidBuffer.joined(separator: "\n")
                segments.append(.mermaid(id: nextID, code: code, isIncomplete: true))
                nextID += 1
            }
            flushMarkdown()
        } else {
            appendTextChunk(normalized, into: &segments, nextID: &nextID)
        }

        if segments.isEmpty {
            return [.markdown(id: 0, text: source)]
        }
        return segments
    }

    private static func appendTextChunk(
        _ chunk: String,
        into segments: inout [MarkdownSegment],
        nextID: inout Int
    ) {
        guard chunk.range(of: ".htm", options: .caseInsensitive) != nil else {
            segments.append(.markdown(id: nextID, text: chunk))
            nextID += 1
            return
        }

        let lines = chunk.components(separatedBy: "\n")
        let n = lines.count
        var mdBuffer: [String] = []
        var activeFenceChar: Character? = nil
        var activeFenceLen = 0
        var i = 0

        func flushMarkdown() {
            let text = mdBuffer.joined(separator: "\n").trimmingCharacters(in: .whitespacesAndNewlines)
            mdBuffer.removeAll(keepingCapacity: true)
            if !text.isEmpty {
                segments.append(.markdown(id: nextID, text: text))
                nextID += 1
            }
        }

        while i < n {
            let line = lines[i]

            if let openChar = activeFenceChar {
                mdBuffer.append(line)
                if isClosingFence(line, char: openChar, minCount: activeFenceLen) {
                    activeFenceChar = nil
                    activeFenceLen = 0
                }
                i += 1
                continue
            }

            if let opened = parseOpeningFence(line) {
                activeFenceChar = opened.char
                activeFenceLen = opened.count
                mdBuffer.append(line)
                i += 1
                continue
            }

            if line.trimmingCharacters(in: .whitespaces).isEmpty {
                mdBuffer.append(line)
                i += 1
                continue
            }

            // 1. GFM Table block (keep entire table intact; preview renders below table)
            if i + 1 < n && isTableHeader(line, separator: lines[i + 1]) {
                var end = i + 2
                while end < n {
                    let row = lines[end]
                    if row.trimmingCharacters(in: .whitespaces).isEmpty
                        || parseOpeningFence(row) != nil
                        || !row.contains("|") {
                        break
                    }
                    end += 1
                }
                let tableText = lines[i..<end].joined(separator: "\n")
                let links = InlineHTMLLinkExtractor.extractLinks(in: tableText)
                if !links.isEmpty {
                    flushMarkdown()
                    segments.append(.htmlBlock(id: nextID, markdown: tableText, links: links, indentLevel: 0))
                    nextID += 1
                } else {
                    mdBuffer.append(contentsOf: lines[i..<end])
                }
                i = end
                continue
            }

            // 2. Blockquote block
            if line.trimmingCharacters(in: .whitespaces).hasPrefix(">") {
                var end = i + 1
                while end < n && lines[end].trimmingCharacters(in: .whitespaces).hasPrefix(">") {
                    end += 1
                }
                let quoteText = lines[i..<end].joined(separator: "\n")
                let links = InlineHTMLLinkExtractor.extractLinks(in: quoteText)
                if !links.isEmpty {
                    flushMarkdown()
                    segments.append(.htmlBlock(id: nextID, markdown: quoteText, links: links, indentLevel: 0))
                    nextID += 1
                } else {
                    mdBuffer.append(contentsOf: lines[i..<end])
                }
                i = end
                continue
            }

            // 3. ATX Heading
            if isATXHeading(line) {
                let links = InlineHTMLLinkExtractor.extractLinks(in: line)
                if !links.isEmpty {
                    flushMarkdown()
                    segments.append(.htmlBlock(id: nextID, markdown: line, links: links, indentLevel: 0))
                    nextID += 1
                } else {
                    mdBuffer.append(line)
                }
                i += 1
                continue
            }

            // 4. Thematic break (check before list items so `- - -` isn't treated as a bullet)
            if isThematicBreak(line) {
                mdBuffer.append(line)
                i += 1
                continue
            }

            // 5. List item (tight/nested list items own their own inline preview)
            if let item = InlineHTMLLinkExtractor.parseListItemPrefix(line) {
                var end = i + 1
                while end < n {
                    let next = lines[end]
                    if next.trimmingCharacters(in: .whitespaces).isEmpty
                        || parseOpeningFence(next) != nil
                        || isATXHeading(next)
                        || isThematicBreak(next)
                        || next.trimmingCharacters(in: .whitespaces).hasPrefix(">")
                        || InlineHTMLLinkExtractor.parseListItemPrefix(next) != nil
                        || (end + 1 < n && isTableHeader(next, separator: lines[end + 1])) {
                        break
                    }
                    if leadingSpaceCount(next) <= item.indentSpaces {
                        break
                    }
                    end += 1
                }
                let itemLines = Array(lines[i..<end])
                let itemText = itemLines.joined(separator: "\n")
                let links = InlineHTMLLinkExtractor.extractLinks(in: itemText)
                if !links.isEmpty {
                    flushMarkdown()
                    let indentLevel = min(4, item.indentSpaces / 2)
                    if itemLines.count == 1,
                       let standalone = InlineHTMLLinkExtractor.standaloneLink(in: item.content) {
                        segments.append(
                            .htmlStandalone(
                                id: nextID,
                                link: standalone,
                                listPrefix: item.marker,
                                indentLevel: indentLevel
                            )
                        )
                    } else {
                        let normalizedItem = itemLines
                            .map { stripLeadingSpaces($0, maxCount: item.indentSpaces) }
                            .joined(separator: "\n")
                        segments.append(
                            .htmlBlock(
                                id: nextID,
                                markdown: normalizedItem,
                                links: links,
                                indentLevel: indentLevel
                            )
                        )
                    }
                    nextID += 1
                } else {
                    mdBuffer.append(contentsOf: itemLines)
                }
                i = end
                continue
            }

            // 6. Plain paragraph
            var end = i + 1
            while end < n {
                let next = lines[end]
                if next.trimmingCharacters(in: .whitespaces).isEmpty
                    || parseOpeningFence(next) != nil
                    || isATXHeading(next)
                    || isThematicBreak(next)
                    || next.trimmingCharacters(in: .whitespaces).hasPrefix(">")
                    || InlineHTMLLinkExtractor.parseListItemPrefix(next) != nil
                    || (end + 1 < n && isTableHeader(next, separator: lines[end + 1])) {
                    break
                }
                end += 1
            }
            let paraLines = Array(lines[i..<end])
            let paraText = paraLines.joined(separator: "\n")
            let links = InlineHTMLLinkExtractor.extractLinks(in: paraText)
            if !links.isEmpty {
                flushMarkdown()
                if let standalone = InlineHTMLLinkExtractor.standaloneLink(in: paraText) {
                    segments.append(
                        .htmlStandalone(
                            id: nextID,
                            link: standalone,
                            listPrefix: nil,
                            indentLevel: 0
                        )
                    )
                } else {
                    segments.append(
                        .htmlBlock(
                            id: nextID,
                            markdown: paraText,
                            links: links,
                            indentLevel: 0
                        )
                    )
                }
                nextID += 1
            } else {
                mdBuffer.append(contentsOf: paraLines)
            }
            i = end
        }

        flushMarkdown()
    }

    private static func leadingSpaceCount(_ line: String) -> Int {
        var count = 0
        for ch in line {
            if ch == " " { count += 1 }
            else if ch == "\t" { count += 4 }
            else { break }
        }
        return count
    }

    private static func stripLeadingSpaces(_ line: String, maxCount: Int) -> String {
        guard maxCount > 0 else { return line }
        var removed = 0
        var idx = line.startIndex
        while idx < line.endIndex && removed < maxCount {
            if line[idx] == " " {
                removed += 1
                idx = line.index(after: idx)
            } else if line[idx] == "\t" {
                removed += 4
                idx = line.index(after: idx)
            } else {
                break
            }
        }
        return String(line[idx...])
    }

    private static func isATXHeading(_ line: String) -> Bool {
        var idx = line.startIndex
        var spaces = 0
        while idx < line.endIndex && spaces < 3 && line[idx] == " " {
            idx = line.index(after: idx)
            spaces += 1
        }
        var hashes = 0
        while idx < line.endIndex && line[idx] == "#" {
            idx = line.index(after: idx)
            hashes += 1
        }
        guard (1...6).contains(hashes) else { return false }
        return idx == line.endIndex || line[idx] == " " || line[idx] == "\t"
    }

    private static func isThematicBreak(_ line: String) -> Bool {
        let trimmed = line.trimmingCharacters(in: .whitespaces)
        guard let first = trimmed.first, first == "-" || first == "*" || first == "_" else {
            return false
        }
        var count = 0
        for ch in trimmed {
            if ch == first { count += 1 }
            else if ch != " " && ch != "\t" { return false }
        }
        return count >= 3
    }

    private static func isTableHeader(_ header: String, separator: String) -> Bool {
        guard header.contains("|") else { return false }
        let trimmed = separator.trimmingCharacters(in: .whitespaces)
        guard trimmed.contains("-") && trimmed.contains("|") else { return false }
        return trimmed.allSatisfy { $0 == "|" || $0 == "-" || $0 == ":" || $0 == " " || $0 == "\t" }
    }

    private static func parseOpeningFence(_ line: String) -> (char: Character, count: Int, language: String)? {
        var idx = line.startIndex
        var spaces = 0
        while idx < line.endIndex && spaces < 3 && line[idx] == " " {
            idx = line.index(after: idx)
            spaces += 1
        }
        guard idx < line.endIndex else { return nil }
        let ch = line[idx]
        guard ch == "`" || ch == "~" else { return nil }
        var end = idx
        var count = 0
        while end < line.endIndex && line[end] == ch {
            end = line.index(after: end)
            count += 1
        }
        guard count >= 3 else { return nil }
        let info = String(line[end...]).trimmingCharacters(in: .whitespaces)
        if ch == "`" && info.contains("`") { return nil }
        let lang = info.split(whereSeparator: { $0.isWhitespace }).first.map { String($0).lowercased() } ?? ""
        return (ch, count, lang)
    }

    private static func isClosingFence(_ line: String, char: Character, minCount: Int) -> Bool {
        var idx = line.startIndex
        var spaces = 0
        while idx < line.endIndex && spaces < 3 && line[idx] == " " {
            idx = line.index(after: idx)
            spaces += 1
        }
        var count = 0
        while idx < line.endIndex && line[idx] == char {
            idx = line.index(after: idx)
            count += 1
        }
        guard count >= minCount else { return false }
        return line[idx...].allSatisfy { $0 == " " || $0 == "\t" }
    }
}

struct MarkdownContentView: View, Equatable {
    let text: String
    let foreground: Color
    var isUserBubble: Bool = false
    var isStreaming = false
    var citations: [Citation]? = nil
    var fullTurnText: String? = nil
    var fullTurnTextProvider: (() -> String?)? = nil
    var enableTextMenu: Bool = true

    static func == (lhs: MarkdownContentView, rhs: MarkdownContentView) -> Bool {
        lhs.text == rhs.text
            && lhs.isUserBubble == rhs.isUserBubble
            && lhs.isStreaming == rhs.isStreaming
            && lhs.foreground == rhs.foreground
            && lhs.citations == rhs.citations
            && lhs.fullTurnText == rhs.fullTurnText
            && lhs.enableTextMenu == rhs.enableTextMenu
    }

    var body: some View {
        let trimmed = MarkdownRenderExtractor.processedText(
            text: text,
            citations: citations,
            streaming: isStreaming
        )
        if !trimmed.isEmpty {
            let segments = MarkdownRenderExtractor.segments(fromProcessed: trimmed)
            let lastIdx = segments.count - 1
            let content = Group {
                if segments.count == 1, case .markdown(_, let singleText) = segments[0] {
                    LeverMarkdown(
                        text: singleText,
                        streaming: isStreaming,
                        isUserBubble: isUserBubble,
                        foreground: foreground
                    )
                    .equatable()
                    .font(.system(size: 15))
                    .foregroundStyle(foreground)
                    .textual.structuredTextStyle(LeverStructuredTextStyle(isUserBubble: isUserBubble))
                } else {
                    VStack(alignment: .leading, spacing: 10) {
                        ForEach(segments.indices, id: \.self) { idx in
                            let segment = segments[idx]
                            let segStreaming = isStreaming && (idx == lastIdx)
                            switch segment {
                            case .markdown(_, let chunk):
                                LeverMarkdown(
                                    text: chunk,
                                    streaming: segStreaming,
                                    isUserBubble: isUserBubble,
                                    foreground: foreground
                                )
                                .equatable()
                                .font(.system(size: 15))
                                .foregroundStyle(foreground)
                                .textual.structuredTextStyle(LeverStructuredTextStyle(isUserBubble: isUserBubble))
                            case .mermaid(_, let code, let isIncomplete):
                                MermaidDiagramCard(
                                    code: code,
                                    isUserBubble: isUserBubble,
                                    isIncomplete: segStreaming && isIncomplete
                                )
                            case .htmlStandalone(_, let link, let listPrefix, let indentLevel):
                                InlineHTMLStandaloneView(
                                    link: link,
                                    listPrefix: listPrefix,
                                    indentLevel: indentLevel,
                                    isUserBubble: isUserBubble,
                                    isStreaming: segStreaming
                                )
                            case .htmlBlock(_, let markdown, let links, let indentLevel):
                                InlineHTMLBlockView(
                                    markdown: markdown,
                                    links: links,
                                    indentLevel: indentLevel,
                                    foreground: foreground,
                                    isUserBubble: isUserBubble,
                                    isStreaming: segStreaming
                                )
                            }
                        }
                    }
                }
            }
            if enableTextMenu {
                content.environment(
                    \.leverMarkdownMenuContext,
                    MarkdownTextMenuContext(
                        messageText: trimmed,
                        fullTurnText: fullTurnText,
                        fullTurnTextProvider: fullTurnTextProvider,
                        allowFallbackMenu: true
                    )
                )
            } else {
                content
            }
        }
    }
}

// MARK: - Inline Native Free Text Selection, Link Previews & Stationary Edit Menu

struct MarkdownTextMenuContext: Equatable {
    let messageText: String
    let fullTurnText: String?
    let fullTurnTextProvider: (() -> String?)?
    let allowFallbackMenu: Bool

    static func == (lhs: MarkdownTextMenuContext, rhs: MarkdownTextMenuContext) -> Bool {
        lhs.messageText == rhs.messageText
            && lhs.fullTurnText == rhs.fullTurnText
            && (lhs.fullTurnTextProvider != nil) == (rhs.fullTurnTextProvider != nil)
            && lhs.allowFallbackMenu == rhs.allowFallbackMenu
    }

    func resolveFullTurnText() -> String? {
        let resolved = fullTurnText ?? fullTurnTextProvider?()
        guard let resolved, !resolved.isEmpty else { return nil }
        return resolved
    }
}

struct WorkspaceFileOpenAction: Equatable {
    let id: String
    let handler: @MainActor (URL) -> Void

    init(id: String = "workspace", handler: @escaping @MainActor (URL) -> Void) {
        self.id = id
        self.handler = handler
    }

    static func == (lhs: WorkspaceFileOpenAction, rhs: WorkspaceFileOpenAction) -> Bool {
        lhs.id == rhs.id
    }

    @MainActor func callAsFunction(_ url: URL) {
        handler(url)
    }
}

extension EnvironmentValues {
    @Entry var leverMarkdownMenuContext: MarkdownTextMenuContext? = nil
    @Entry var leverOpenFileInWorkspace: WorkspaceFileOpenAction? = nil
}

extension View {
    /// Presents a stationary native iOS `UIEditMenuInteraction` bar right at the long-press point
    /// for non-`UITextView` surfaces (such as bubble padding, streaming text, or table/math fallbacks)
    /// without intercepting inline `UITextView` selection or link preview menus.
    func leverTextEditMenu(
        text: String,
        fullTurnText: String? = nil,
        fullTurnTextProvider: (() -> String?)? = nil,
        isUserBubble: Bool = false,
        isStreaming: Bool = false,
        enabled: Bool = true
    ) -> some View {
        modifier(
            LeverTextEditMenuModifier(
                text: text,
                fullTurnText: fullTurnText,
                fullTurnTextProvider: fullTurnTextProvider,
                isUserBubble: isUserBubble,
                isStreaming: isStreaming,
                enabled: enabled,
                onInlineSelect: nil,
                injectMenuContext: true
            )
        )
    }
}

private struct StreamingFallbackEditMenuModifier: ViewModifier {
    let text: String
    let isUserBubble: Bool
    let isStreaming: Bool
    @Environment(\.leverMarkdownMenuContext) private var menuContext

    func body(content: Content) -> some View {
        if let menuContext, menuContext.allowFallbackMenu {
            content.modifier(
                LeverTextEditMenuModifier(
                    text: menuContext.messageText.isEmpty ? text : menuContext.messageText,
                    fullTurnText: menuContext.fullTurnText,
                    fullTurnTextProvider: menuContext.fullTurnTextProvider,
                    isUserBubble: isUserBubble,
                    isStreaming: isStreaming,
                    enabled: true,
                    onInlineSelect: nil,
                    injectMenuContext: false
                )
            )
        } else {
            content
        }
    }
}

private struct LeverTextEditMenuModifier: ViewModifier {
    let text: String
    let fullTurnText: String?
    let fullTurnTextProvider: (() -> String?)?
    let isUserBubble: Bool
    let isStreaming: Bool
    let enabled: Bool
    let onInlineSelect: ((Bool) -> Void)?
    let injectMenuContext: Bool

    @State private var isMenuVisible = false

    func body(content: Content) -> some View {
        if enabled && !text.isEmpty {
            let decorated = content
                .opacity(isUserBubble && isMenuVisible ? 0.86 : 1.0)
                .background {
                    if !isUserBubble {
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .fill(isMenuVisible ? LeverTheme.surfaceInset.opacity(0.65) : .clear)
                            .padding(.horizontal, -6)
                            .padding(.vertical, -3)
                            .allowsHitTesting(false)
                    }
                }
                .animation(.easeOut(duration: 0.14), value: isMenuVisible)
                .background(
                    EditMenuAnchorView(
                        text: text,
                        fullTurnText: fullTurnText,
                        fullTurnTextProvider: fullTurnTextProvider,
                        onMenuVisibilityChange: { visible in
                            if isMenuVisible != visible {
                                isMenuVisible = visible
                            }
                        },
                        onInlineSelect: onInlineSelect
                    )
                )
            if injectMenuContext {
                decorated.environment(
                    \.leverMarkdownMenuContext,
                    MarkdownTextMenuContext(
                        messageText: text,
                        fullTurnText: fullTurnText,
                        fullTurnTextProvider: fullTurnTextProvider,
                        allowFallbackMenu: false
                    )
                )
            } else {
                decorated
            }
        } else {
            content
        }
    }
}

private struct EditMenuAnchorView: UIViewRepresentable {
    let text: String
    let fullTurnText: String?
    let fullTurnTextProvider: (() -> String?)?
    let onMenuVisibilityChange: (Bool) -> Void
    let onInlineSelect: ((Bool) -> Void)?

    func makeUIView(context: Context) -> EditMenuAnchorUIView {
        let view = EditMenuAnchorUIView()
        view.update(
            text: text,
            fullTurnText: fullTurnText,
            fullTurnTextProvider: fullTurnTextProvider,
            onMenuVisibilityChange: onMenuVisibilityChange,
            onInlineSelect: onInlineSelect
        )
        return view
    }

    func updateUIView(_ uiView: EditMenuAnchorUIView, context: Context) {
        uiView.update(
            text: text,
            fullTurnText: fullTurnText,
            fullTurnTextProvider: fullTurnTextProvider,
            onMenuVisibilityChange: onMenuVisibilityChange,
            onInlineSelect: onInlineSelect
        )
        uiView.attachGestureIfNeeded()
    }

    static func dismantleUIView(_ uiView: EditMenuAnchorUIView, coordinator: ()) {
        uiView.dismissAndDetach()
    }
}

private final class EditMenuAnchorUIView: UIView, UIGestureRecognizerDelegate, UIEditMenuInteractionDelegate {
    private static weak var activePresenter: EditMenuAnchorUIView?
    private static let allAttached = NSHashTable<EditMenuAnchorUIView>.weakObjects()

    private var text: String = ""
    private var fullTurnText: String?
    private var fullTurnTextProvider: (() -> String?)?
    private var onMenuVisibilityChange: ((Bool) -> Void)?
    private var onInlineSelect: ((Bool) -> Void)?

    private var editMenuInteraction: UIEditMenuInteraction?
    private lazy var longPressGesture: UILongPressGestureRecognizer = {
        let gesture = UILongPressGestureRecognizer(target: self, action: #selector(handleLongPress(_:)))
        gesture.minimumPressDuration = 0.38
        gesture.allowableMovement = 10
        gesture.cancelsTouchesInView = true
        gesture.delaysTouchesBegan = false
        gesture.delegate = self
        return gesture
    }()

    private weak var attachedContainer: UIView?
    private var lastSourcePoint: CGPoint = .zero
    private var menuPresented = false
    private var touchStartScrollOffsets: [InlineTextSelectionScrollGuard.ScrollOffsetSnapshot] = []

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isOpaque = false
        isUserInteractionEnabled = true
        let interaction = UIEditMenuInteraction(delegate: self)
        addInteraction(interaction)
        editMenuInteraction = interaction
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    /// Pass all touches through so taps, Markdown links, copy buttons, `UITextView` selection,
    /// and scroll gestures run with zero interception until a stationary long-press fires.
    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
        nil
    }

    override func willMove(toWindow newWindow: UIWindow?) {
        super.willMove(toWindow: newWindow)
        if newWindow == nil {
            dismissAndDetach()
        }
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window != nil {
            attachGestureIfNeeded()
        }
    }

    func update(
        text: String,
        fullTurnText: String?,
        fullTurnTextProvider: (() -> String?)?,
        onMenuVisibilityChange: @escaping (Bool) -> Void,
        onInlineSelect: ((Bool) -> Void)?
    ) {
        self.text = text
        self.fullTurnText = fullTurnText
        self.fullTurnTextProvider = fullTurnTextProvider
        self.onMenuVisibilityChange = onMenuVisibilityChange
        self.onInlineSelect = onInlineSelect
    }

    func attachGestureIfNeeded() {
        guard window != nil else { return }
        if let existing = attachedContainer, existing.window != nil, isDescendant(of: existing) {
            return
        }
        guard let target = resolveGestureContainer() else { return }
        if attachedContainer === target { return }
        detachGesture()
        target.addGestureRecognizer(longPressGesture)
        attachedContainer = target
        Self.allAttached.add(self)
    }

    func dismissAndDetach() {
        if menuPresented {
            menuPresented = false
            editMenuInteraction?.dismissMenu()
            if Self.activePresenter === self {
                Self.activePresenter = nil
            }
            let notify = onMenuVisibilityChange
            DispatchQueue.main.async { notify?(false) }
        }
        detachGesture()
    }

    private func detachGesture() {
        if let container = attachedContainer {
            container.removeGestureRecognizer(longPressGesture)
            attachedContainer = nil
        }
        touchStartScrollOffsets.removeAll(keepingCapacity: true)
        Self.allAttached.remove(self)
    }

    private func resolveGestureContainer() -> UIView? {
        var current = superview
        var lastInteractive: UIView?
        while let view = current, !(view is UIWindow) {
            if view is UICollectionViewCell || view is UITableViewCell || view is UIScrollView {
                return view
            }
            if view.isUserInteractionEnabled {
                lastInteractive = view
            }
            current = view.superview
        }
        return lastInteractive ?? superview
    }

    private func isExcludedInteractiveView(_ view: UIView) -> Bool {
        var current: UIView? = view
        while let candidate = current {
            if candidate === attachedContainer { break }
            // Textual uses a custom UITextInput for selection inside scrollable tables.
            if candidate is UIControl || candidate is UITextInput {
                return true
            }
            if NSStringFromClass(type(of: candidate)).hasPrefix("WK") {
                return true
            }
            current = candidate.superview
        }
        return false
    }

    private func hasSmallerOverlappingAnchor(for touch: UITouch) -> Bool {
        guard let myWindow = window else { return false }
        let myArea = bounds.width * bounds.height
        for other in Self.allAttached.allObjects where other !== self {
            guard other.window === myWindow,
                  !other.isHidden,
                  other.alpha > 0.01,
                  other.attachedContainer === attachedContainer else {
                continue
            }
            let p = touch.location(in: other)
            guard other.bounds.contains(p) else { continue }
            let otherArea = other.bounds.width * other.bounds.height
            if otherArea < myArea - 1 || (other.onInlineSelect != nil && onInlineSelect == nil) {
                return true
            }
        }
        return false
    }

    private func findSingleInlineTextView() -> InlineSelectableUITextView? {
        guard let container = attachedContainer, window != nil else { return nil }
        let myFrame = convert(bounds, to: container).insetBy(dx: -2, dy: -2)
        var found: [InlineSelectableUITextView] = []
        func walk(_ view: UIView) {
            if let tv = view as? InlineSelectableUITextView, !tv.isHidden, tv.alpha > 0.01 {
                let rect = tv.convert(tv.bounds, to: container)
                if myFrame.intersects(rect) {
                    found.append(tv)
                }
                return
            }
            for sub in view.subviews {
                walk(sub)
            }
        }
        walk(container)
        return found.count == 1 ? found[0] : nil
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        guard window != nil, !isHidden, alpha > 0.01, bounds.width > 1, bounds.height > 1 else {
            return false
        }
        guard let touchView = touch.view, !isExcludedInteractiveView(touchView) else {
            return false
        }
        let ancestors = InlineTextSelectionScrollGuard.enclosingScrollViews(of: self)
        if ancestors.contains(where: InlineTextSelectionScrollGuard.isScrollViewActivelyMoving) {
            touchStartScrollOffsets.removeAll(keepingCapacity: true)
            return false
        }
        let point = touch.location(in: self)
        guard bounds.contains(point) else { return false }
        guard !hasSmallerOverlappingAnchor(for: touch) else { return false }
        touchStartScrollOffsets = InlineTextSelectionScrollGuard.snapshotOffsets(of: ancestors)
        return true
    }

    override func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
        if gestureRecognizer === longPressGesture {
            if InlineTextSelectionScrollGuard.isAnyEnclosingScrollViewMoving(of: self)
                || InlineTextSelectionScrollGuard.hasAnySnapshotMoved(touchStartScrollOffsets) {
                return false
            }
        }
        return super.gestureRecognizerShouldBegin(gestureRecognizer)
    }

    @objc private func handleLongPress(_ gesture: UILongPressGestureRecognizer) {
        guard gesture.state == .began, window != nil, let interaction = editMenuInteraction else { return }
        if let previous = Self.activePresenter, previous !== self {
            previous.editMenuInteraction?.dismissMenu()
        }
        let point = gesture.location(in: self)
        let clampedX = min(max(point.x, 12), max(12, bounds.width - 12))
        let clampedY = min(max(point.y, 12), max(12, bounds.height - 12))
        lastSourcePoint = CGPoint(x: clampedX, y: clampedY)
        Haptics.light()
        Self.activePresenter = self
        menuPresented = true
        onMenuVisibilityChange?(true)

        let config = UIEditMenuConfiguration(identifier: nil, sourcePoint: lastSourcePoint)
        config.preferredArrowDirection = .automatic
        interaction.presentEditMenu(with: config)
    }

    func editMenuInteraction(
        _ interaction: UIEditMenuInteraction,
        menuFor configuration: UIEditMenuConfiguration,
        suggestedActions: [UIMenuElement]
    ) -> UIMenu? {
        var actions: [UIAction] = []
        let resolvedFull = fullTurnText ?? fullTurnTextProvider?()
        if let full = resolvedFull, !full.isEmpty, full != text {
            actions.append(
                UIAction(title: L("复制本段", "Copy Block"), image: UIImage(systemName: "doc.on.doc")) { [weak self] _ in
                    guard let self else { return }
                    UIPasteboard.general.string = self.text
                    Haptics.light()
                }
            )
            actions.append(
                UIAction(title: L("复制整轮", "Copy Full Reply"), image: UIImage(systemName: "doc.on.doc.fill")) { _ in
                    UIPasteboard.general.string = full
                    Haptics.light()
                }
            )
        } else {
            actions.append(
                UIAction(title: L("复制", "Copy"), image: UIImage(systemName: "doc.on.doc")) { [weak self] _ in
                    guard let self else { return }
                    UIPasteboard.general.string = self.text
                    Haptics.light()
                }
            )
        }

        if let openInline = onInlineSelect {
            actions.append(
                UIAction(title: L("自由选择", "Select Text"), image: UIImage(systemName: "text.cursor")) { _ in
                    Haptics.light()
                    interaction.dismissMenu()
                    DispatchQueue.main.async {
                        openInline(false)
                    }
                }
            )
            actions.append(
                UIAction(title: L("全选", "Select All"), image: UIImage(systemName: "selection.pin.in.out")) { _ in
                    Haptics.light()
                    interaction.dismissMenu()
                    DispatchQueue.main.async {
                        openInline(true)
                    }
                }
            )
        } else if let targetTextView = findSingleInlineTextView(), targetTextView.attributedText.length > 0 {
            actions.append(
                UIAction(title: L("全选", "Select All"), image: UIImage(systemName: "selection.pin.in.out")) { [weak targetTextView] _ in
                    guard let targetTextView, targetTextView.window != nil else { return }
                    Haptics.light()
                    interaction.dismissMenu()
                    DispatchQueue.main.async {
                        targetTextView.becomeFirstResponder()
                        targetTextView.selectAll(nil)
                    }
                }
            )
        }
        return UIMenu(children: actions)
    }

    func editMenuInteraction(
        _ interaction: UIEditMenuInteraction,
        targetRectFor configuration: UIEditMenuConfiguration
    ) -> CGRect {
        let height: CGFloat = 18
        let y = min(max(0, lastSourcePoint.y - height * 0.5), max(0, bounds.height - height))
        return CGRect(x: lastSourcePoint.x - 1, y: y, width: 2, height: height)
    }

    func editMenuInteraction(
        _ interaction: UIEditMenuInteraction,
        willDismissMenuFor configuration: UIEditMenuConfiguration,
        animator: any UIEditMenuInteractionAnimating
    ) {
        animator.addCompletion { [weak self] in
            guard let self else { return }
            self.menuPresented = false
            if Self.activePresenter === self {
                Self.activePresenter = nil
            }
            self.onMenuVisibilityChange?(false)
        }
    }
}

// MARK: - Inline Selectable Markdown AST, Builder & Cache

enum InlineMarkdownBlock: Sendable {
    struct OrderedItem: Sendable {
        let ordinal: Int
        let blocks: [InlineMarkdownBlock]
    }

    case attributed(key: String, text: SendableAttributedString, topSpacing: CGFloat, bottomSpacing: CGFloat)
    case codeBlock(
        key: String,
        language: String,
        code: String,
        attributedCode: SendableAttributedString,
        topSpacing: CGFloat,
        bottomSpacing: CGFloat
    )
    case table(
        table: MarkdownTableData,
        topSpacing: CGFloat,
        bottomSpacing: CGFloat
    )
    case blockQuote(children: [InlineMarkdownBlock], topSpacing: CGFloat, bottomSpacing: CGFloat)
    case unorderedList(depth: Int, items: [[InlineMarkdownBlock]], bottomSpacing: CGFloat)
    case orderedList(items: [OrderedItem], bottomSpacing: CGFloat)
    case thematicBreak(verticalPadding: CGFloat)
    case structuredFallback(
        key: String,
        prepared: PreparedMarkdown,
        plainFallback: String,
        topSpacing: CGFloat,
        bottomSpacing: CGFloat
    )
}

@MainActor
private final class InlineMarkdownBlockCache {
    static let shared = InlineMarkdownBlockCache()

    private let blockCache = BoundedLRUCache<[InlineMarkdownBlock]>(
        countLimit: 600,
        totalCostLimit: 18 * 1024 * 1024
    )
    private let codeCache = BoundedLRUCache<(key: String, text: NSAttributedString)>(
        countLimit: 320,
        totalCostLimit: 6 * 1024 * 1024
    )

    private static let lightTraits = UITraitCollection(userInterfaceStyle: .light)
    private static let darkTraits = UITraitCollection(userInterfaceStyle: .dark)

    private init() {}

    func clear() {
        blockCache.removeAll()
        codeCache.removeAll()
    }

    static func foregroundToken(for color: Color, isUserBubble: Bool) -> String {
        if isUserBubble && color == LeverTheme.userBubbleInk { return "u" }
        if color == LeverTheme.inkPrimary { return "p" }
        if color == LeverTheme.inkSecondary { return "s" }
        if color == LeverTheme.inkTertiary { return "t" }
        if color == LeverTheme.approvalAmber { return "a" }
        let ui = UIColor(color)
        let l = ui.resolvedColor(with: lightTraits)
        let d = ui.resolvedColor(with: darkTraits)
        var lr: CGFloat = 0, lg: CGFloat = 0, lb: CGFloat = 0, la: CGFloat = 0
        var dr: CGFloat = 0, dg: CGFloat = 0, db: CGFloat = 0, da: CGFloat = 0
        l.getRed(&lr, green: &lg, blue: &lb, alpha: &la)
        d.getRed(&dr, green: &dg, blue: &db, alpha: &da)
        return String(
            format: "c%.2f,%.2f,%.2f,%.2f/%.2f,%.2f,%.2f,%.2f",
            lr, lg, lb, la, dr, dg, db, da
        )
    }

    /// O(1) fast path: returns background-prebuilt inline blocks stored on `PreparedMarkdown`
    /// for standard assistant (`inkPrimary`) and user bubble (`userBubbleInk`) colors, falling
    /// back to an on-demand LRU cache only for custom tones or un-prebuilt streaming promotions.
    func resolveBlocks(
        for prepared: PreparedMarkdown,
        isUserBubble: Bool,
        foreground: Color
    ) -> (key: String, blocks: [InlineMarkdownBlock]) {
        if !isUserBubble, foreground == LeverTheme.inkPrimary, let prebuilt = prepared.assistantInlineBlocks {
            return ("0|p|\(prepared.sourceKey)", prebuilt)
        }
        if isUserBubble, foreground == LeverTheme.userBubbleInk, let prebuilt = prepared.userInlineBlocks {
            return ("1|u|\(prepared.sourceKey)", prebuilt)
        }
        let token = Self.foregroundToken(for: foreground, isUserBubble: isUserBubble)
        let key = "\(isUserBubble ? 1 : 0)|\(token)|\(prepared.sourceKey)"
        if let hit = blockCache.get(key) {
            return (key, hit)
        }
        let built = InlineMarkdownBuilder.buildBlocks(
            from: prepared.value,
            cachePrefix: key,
            isUserBubble: isUserBubble,
            textColor: UIColor(foreground),
            foregroundTag: token,
            compactSpacing: false
        )
        blockCache.set(key, value: built, cost: max(256, prepared.source.utf8.count * 6))
        return (key, built)
    }

    func codeAttributed(code: String) -> (key: String, text: NSAttributedString) {
        let key = "code|\(code.utf8.count)|\(MarkdownFastHash.fnv1a64(code))"
        if let hit = codeCache.get(key) {
            return hit
        }
        let attr = InlineMarkdownBuilder.buildCodeAttributed(code: code)
        let entry = (key: key, text: attr)
        codeCache.set(key, value: entry, cost: max(128, code.utf8.count * 4))
        return entry
    }
}

/// Converts parsed Markdown into hybrid inline blocks where contiguous prose, headings, and simple
/// (nested) lists merge into a single dynamic Light/Dark `NSAttributedString` for native in-place
/// `UITextView` selection and link preview menus, while code block cards, quote bars, dividers,
/// tables, math formulas, and inline images keep their crisp native layout.
/// All constructors used here (`UIFont`, dynamic `UIColor`, `NSMutableParagraphStyle`, `NSTextTab`,
/// `NSAttributedString`) are safe to invoke off the main thread during background prewarming.
private enum InlineMarkdownBuilder {
    private static let headingScales: [CGFloat] = [1.24, 1.14, 1.06, 1.0, 0.95, 0.92]

    static let assistantPrimaryColor = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.957, green: 0.957, blue: 0.965, alpha: 1)
            : UIColor(red: 0.067, green: 0.067, blue: 0.078, alpha: 1)
    }
    static let userPrimaryColor = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.067, green: 0.067, blue: 0.078, alpha: 1)
            : UIColor.white
    }
    private static let assistantLinkColor = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.376, green: 0.647, blue: 0.980, alpha: 1)
            : UIColor(red: 0.145, green: 0.388, blue: 0.922, alpha: 1)
    }
    private static let userLinkColor = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.114, green: 0.306, blue: 0.847, alpha: 1)
            : UIColor(red: 0.376, green: 0.647, blue: 0.980, alpha: 1)
    }
    private static let assistantQuoteColor = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.631, green: 0.631, blue: 0.667, alpha: 1)
            : UIColor(red: 0.322, green: 0.322, blue: 0.357, alpha: 1)
    }
    private static let userQuoteColor = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.067, green: 0.067, blue: 0.078, alpha: 0.86)
            : UIColor.white.withAlphaComponent(0.86)
    }
    private static let assistantInlineCodeBg = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor.white.withAlphaComponent(0.08)
            : UIColor.black.withAlphaComponent(0.08)
    }
    private static let userInlineCodeBg = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor.black.withAlphaComponent(0.08)
            : UIColor.white.withAlphaComponent(0.16)
    }
    private static let codeBlockBg = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.133, green: 0.133, blue: 0.153, alpha: 1)
            : UIColor(red: 0.941, green: 0.941, blue: 0.949, alpha: 1)
    }
    private static let userTableBodyColor = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.067, green: 0.067, blue: 0.078, alpha: 0.90)
            : UIColor.white.withAlphaComponent(0.90)
    }
    private static let tertiaryColor = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.443, green: 0.443, blue: 0.478, alpha: 1)
            : UIColor(red: 0.541, green: 0.541, blue: 0.576, alpha: 1)
    }

    private struct StyleConfig {
        let isUserBubble: Bool
        let textColor: UIColor
        let foregroundTag: String
        let linkColor: UIColor
        let inlineCodeBg: UIColor
        let quoteColor: UIColor
        let tableBodyColor: UIColor

        init(isUserBubble: Bool, textColor: UIColor, foregroundTag: String = "p") {
            self.isUserBubble = isUserBubble
            self.textColor = textColor
            self.foregroundTag = foregroundTag
            self.linkColor = isUserBubble ? userLinkColor : assistantLinkColor
            self.inlineCodeBg = isUserBubble ? userInlineCodeBg : assistantInlineCodeBg
            self.quoteColor = isUserBubble ? userQuoteColor : assistantQuoteColor
            if isUserBubble {
                self.tableBodyColor = (textColor === InlineMarkdownBuilder.userPrimaryColor)
                    ? InlineMarkdownBuilder.userTableBodyColor
                    : textColor.withAlphaComponent(0.90)
            } else {
                self.tableBodyColor = (textColor === InlineMarkdownBuilder.assistantPrimaryColor)
                    ? InlineMarkdownBuilder.assistantQuoteColor
                    : textColor.withAlphaComponent(0.90)
            }
        }
    }

    nonisolated static func buildCodeAttributed(code: String) -> NSAttributedString {
        let style = NSMutableParagraphStyle()
        style.lineSpacing = 12.6 * 0.24
        return NSAttributedString(
            string: code,
            attributes: [
                .font: UIFont.monospacedSystemFont(ofSize: 12.6, weight: .regular),
                .foregroundColor: assistantPrimaryColor,
                .paragraphStyle: style,
            ]
        )
    }

    nonisolated static func buildBlocks(
        from source: AttributedString,
        cachePrefix: String,
        isUserBubble: Bool,
        textColor: UIColor,
        foregroundTag: String = "p",
        compactSpacing: Bool
    ) -> [InlineMarkdownBlock] {
        guard !source.runs.isEmpty else { return [] }
        let fullSlice = source[source.startIndex..<source.endIndex]
        let config = StyleConfig(isUserBubble: isUserBubble, textColor: textColor, foregroundTag: foregroundTag)
        var counter = 0
        return extractBlocks(
            in: fullSlice,
            parent: nil,
            listDepth: 0,
            compactSpacing: compactSpacing,
            config: config,
            cachePrefix: cachePrefix,
            counter: &counter
        )
    }

    nonisolated static func buildTableData(
        from slice: AttributedSubstring,
        tableIntent: PresentationIntent.IntentType?,
        columns: [PresentationIntent.TableColumn],
        isUserBubble: Bool,
        textColor: UIColor,
        foregroundTag: String,
        includeFlattened: Bool
    ) -> MarkdownTableData? {
        guard !containsStructuredOnlyContent(slice) else { return nil }
        let rowGroups = DirectMarkdownBuilder.splitBlockRuns(in: slice, parent: tableIntent)
        guard !rowGroups.isEmpty else { return nil }

        struct ParsedRow {
            let isHeader: Bool
            let cells: [(colIndex: Int, slice: AttributedSubstring)]
        }

        var parsedRows: [ParsedRow] = []
        parsedRows.reserveCapacity(rowGroups.count)
        var columnCount = columns.count

        for (rowIntent, rowRange) in rowGroups {
            let isHeader: Bool = {
                if case .tableHeaderRow = rowIntent?.kind { return true }
                return false
            }()
            let rowSlice = slice[rowRange]
            let cellGroups = DirectMarkdownBuilder.splitBlockRuns(in: rowSlice, parent: rowIntent)
            var rowCells: [(colIndex: Int, slice: AttributedSubstring)] = []
            rowCells.reserveCapacity(cellGroups.count)
            var fallbackCol = 0
            for (cellIntent, cellRange) in cellGroups {
                let colIndex: Int
                if case .tableCell(let idx) = cellIntent?.kind, idx >= 0 {
                    colIndex = idx
                } else {
                    colIndex = fallbackCol
                }
                fallbackCol = colIndex + 1
                columnCount = max(columnCount, colIndex + 1)
                rowCells.append((colIndex: colIndex, slice: rowSlice[cellRange]))
            }
            parsedRows.append(ParsedRow(isHeader: isHeader, cells: rowCells))
        }

        guard columnCount > 0, !parsedRows.isEmpty else { return nil }

        var alignments: [MarkdownTableColumnAlignment] = []
        alignments.reserveCapacity(columnCount)
        for col in 0..<columnCount {
            if col < columns.count {
                switch columns[col].alignment {
                case .left: alignments.append(.leading)
                case .center: alignments.append(.center)
                case .right: alignments.append(.trailing)
                @unknown default: alignments.append(.leading)
                }
            } else {
                alignments.append(.leading)
            }
        }

        let config = StyleConfig(isUserBubble: isUserBubble, textColor: textColor, foregroundTag: foregroundTag)
        let cellStyles: [NSParagraphStyle] = alignments.map { align in
            let style = NSMutableParagraphStyle()
            style.lineSpacing = 12.5 * 0.24
            style.alignment = align.textAlignment
            style.lineBreakMode = .byWordWrapping
            return style
        }
        let emptyCell = SendableAttributedString(NSAttributedString())

        var hash = MarkdownFastHash.offsetBasis
        MarkdownFastHash.combine(&hash, byte: isUserBubble ? 1 : 0)
        MarkdownFastHash.combine(&hash, string: foregroundTag)
        MarkdownFastHash.combine(&hash, int: columnCount)
        MarkdownFastHash.combine(&hash, int: parsedRows.count)
        for align in alignments {
            switch align {
            case .leading: MarkdownFastHash.combine(&hash, byte: 0)
            case .center: MarkdownFastHash.combine(&hash, byte: 1)
            case .trailing: MarkdownFastHash.combine(&hash, byte: 2)
            }
        }

        var rows: [MarkdownTableData.Row] = []
        rows.reserveCapacity(parsedRows.count)
        var plainLines: [String] = []
        plainLines.reserveCapacity(parsedRows.count)
        let flattened = includeFlattened ? NSMutableAttributedString() : nil

        for parsedRow in parsedRows {
            MarkdownFastHash.combine(&hash, byte: parsedRow.isHeader ? 0x11 : 0x10)
            var cells = Array(repeating: emptyCell, count: columnCount)
            var plainCells = Array(repeating: "", count: columnCount)
            let cellColor = parsedRow.isHeader ? config.textColor : config.tableBodyColor
            let cellWeight: UIFont.Weight = parsedRow.isHeader ? .semibold : .regular

            let flatStyle: NSMutableParagraphStyle?
            if let flattened {
                appendNewlineIfNeeded(to: flattened)
                let style = NSMutableParagraphStyle()
                style.lineSpacing = 13.5 * 0.24
                style.paragraphSpacing = parsedRow.isHeader ? 6 : 4
                flatStyle = style
            } else {
                flatStyle = nil
            }

            var cellSlicesByCol: [AttributedSubstring?] = Array(repeating: nil, count: columnCount)
            for entry in parsedRow.cells where entry.colIndex >= 0 && entry.colIndex < columnCount {
                cellSlicesByCol[entry.colIndex] = entry.slice
            }

            for col in 0..<columnCount {
                MarkdownFastHash.combine(&hash, byte: 0x1F)
                if let cellSlice = cellSlicesByCol[col] {
                    for run in cellSlice.runs {
                        let chunk = String(cellSlice[run.range].characters)
                        MarkdownFastHash.combine(&hash, string: chunk)
                        MarkdownFastHash.combine(&hash, int: Int(run.inlinePresentationIntent?.rawValue ?? 0))
                        if let link = run.link {
                            MarkdownFastHash.combine(&hash, byte: 0x1E)
                            MarkdownFastHash.combine(&hash, string: link.absoluteString)
                        }
                    }

                    let cellBuffer = NSMutableAttributedString()
                    appendInline(
                        cellSlice,
                        into: cellBuffer,
                        baseSize: 12.5,
                        baseWeight: cellWeight,
                        defaultColor: cellColor,
                        paragraphStyle: cellStyles[col],
                        config: config,
                        includeAttachmentDescriptions: false,
                        monospacedDigits: true,
                        linkAttributeKey: MarkdownTableLinkAttributeKey
                    )
                    trimTrailingNewlines(in: cellBuffer)
                    if cellBuffer.length > 0 {
                        cells[col] = SendableAttributedString(NSAttributedString(attributedString: cellBuffer))
                        plainCells[col] = cellBuffer.string
                    }
                }

                if let flattened, let flatStyle {
                    if col > 0 {
                        flattened.append(
                            NSAttributedString(
                                string: "  |  ",
                                attributes: [
                                    .font: UIFont.systemFont(ofSize: 13.5, weight: .regular),
                                    .foregroundColor: config.isUserBubble ? config.quoteColor : tertiaryColor,
                                    .paragraphStyle: flatStyle,
                                ]
                            )
                        )
                    }
                    if let cellSlice = cellSlicesByCol[col] {
                        appendInline(
                            cellSlice,
                            into: flattened,
                            baseSize: 13.5,
                            baseWeight: parsedRow.isHeader ? .semibold : .regular,
                            defaultColor: config.textColor,
                            paragraphStyle: flatStyle,
                            config: config,
                            includeAttachmentDescriptions: true
                        )
                    }
                }
            }

            rows.append(MarkdownTableData.Row(isHeader: parsedRow.isHeader, cells: cells))
            plainLines.append(plainCells.joined(separator: " | "))
        }

        let flattenedSnapshot: SendableAttributedString?
        if let flattened {
            zeroTrailingParagraphSpacing(in: flattened)
            flattenedSnapshot = flattened.length > 0
                ? SendableAttributedString(NSAttributedString(attributedString: flattened))
                : nil
        } else {
            flattenedSnapshot = nil
        }

        let key = "tbl|\(isUserBubble ? 1 : 0)|\(foregroundTag)|\(parsedRows.count)x\(columnCount)|\(hash)"
        return MarkdownTableData(
            key: key,
            alignments: alignments,
            rows: rows,
            plainFallback: plainLines.joined(separator: "\n"),
            flattenedAttributed: flattenedSnapshot
        )
    }

    private static func trimTrailingNewlines(in output: NSMutableAttributedString) {
        while output.length > 0 {
            let lastChar = output.mutableString.character(at: output.length - 1)
            if lastChar == 0x0A || lastChar == 0x0D {
                output.deleteCharacters(in: NSRange(location: output.length - 1, length: 1))
            } else {
                break
            }
        }
    }

    /// Flattens a single `.structuredFallback` block (table, math, image) into styled selectable
    /// text when the user enters in-place free selection on that fallback block.
    static func buildFallbackAttributed(
        prepared: PreparedMarkdown,
        plainFallback: String,
        isUserBubble: Bool,
        textColor: UIColor
    ) -> NSAttributedString {
        let source = prepared.value
        let config = StyleConfig(isUserBubble: isUserBubble, textColor: textColor)
        guard !source.runs.isEmpty else {
            return plainAttributed(plainFallback, color: textColor)
        }
        let result = NSMutableAttributedString()
        let fullSlice = source[source.startIndex..<source.endIndex]
        appendFlattenedFallbackBlocks(
            from: fullSlice,
            parent: nil,
            into: result,
            baseIndent: 0,
            listDepth: 0,
            textColor: textColor,
            compactSpacing: false,
            config: config
        )
        zeroTrailingParagraphSpacing(in: result)
        return result.length > 0 ? result : plainAttributed(plainFallback, color: textColor)
    }

    private static func plainAttributed(_ text: String, color: UIColor) -> NSAttributedString {
        let style = NSMutableParagraphStyle()
        style.lineSpacing = 15 * 0.28
        return NSAttributedString(
            string: text,
            attributes: [
                .font: UIFont.systemFont(ofSize: 15, weight: .regular),
                .foregroundColor: color,
                .paragraphStyle: style,
            ]
        )
    }

    private static func containsStructuredOnlyContent(_ slice: AttributedSubstring) -> Bool {
        for run in slice.runs {
            if run.imageURL != nil || run.textual.attachment != nil {
                return true
            }
        }
        return false
    }

    private static func canFlattenList(
        _ slice: AttributedSubstring,
        listIntent: PresentationIntent.IntentType?
    ) -> Bool {
        guard !containsStructuredOnlyContent(slice) else { return false }
        let items = DirectMarkdownBuilder.splitBlockRuns(in: slice, parent: listIntent)
        for (itemIntent, itemRange) in items {
            let children = DirectMarkdownBuilder.splitBlockRuns(in: slice[itemRange], parent: itemIntent)
            for (childIntent, childRange) in children {
                switch childIntent?.kind {
                case .paragraph, nil, .header:
                    continue
                case .unorderedList, .orderedList:
                    if !canFlattenList(slice[childRange], listIntent: childIntent) {
                        return false
                    }
                default:
                    return false
                }
            }
        }
        return true
    }

    private static func extractBlocks(
        in content: AttributedSubstring,
        parent: PresentationIntent.IntentType?,
        listDepth: Int,
        compactSpacing: Bool,
        config: StyleConfig,
        cachePrefix: String,
        counter: inout Int
    ) -> [InlineMarkdownBlock] {
        let groups = DirectMarkdownBuilder.splitBlockRuns(in: content, parent: parent)
        guard !groups.isEmpty else { return [] }

        var blocks: [InlineMarkdownBlock] = []
        blocks.reserveCapacity(groups.count)
        let buffer = NSMutableAttributedString()
        var pendingTopSpacing: CGFloat = 0
        var pendingBottomSpacing: CGFloat = 0

        func flushBuffer(isFinal: Bool) {
            guard buffer.length > 0 else { return }
            zeroTrailingParagraphSpacing(in: buffer)
            let snapshot = SendableAttributedString(NSAttributedString(attributedString: buffer))
            buffer.setAttributedString(NSAttributedString())
            let key = "\(cachePrefix)#a\(counter)"
            counter += 1
            blocks.append(
                .attributed(
                    key: key,
                    text: snapshot,
                    topSpacing: pendingTopSpacing,
                    bottomSpacing: isFinal ? 0 : pendingBottomSpacing
                )
            )
            pendingTopSpacing = 0
            pendingBottomSpacing = 0
        }

        let defaultParagraphBottom: CGFloat = (config.isUserBubble || compactSpacing) ? 6 : 10

        for (idx, (intent, range)) in groups.enumerated() {
            let isFirst = (idx == 0)
            let isLast = (idx == groups.count - 1)
            let slice = content[range]

            switch intent?.kind {
            case .paragraph, nil:
                if containsStructuredOnlyContent(slice) {
                    flushBuffer(isFinal: false)
                    blocks.append(
                        makeStructuredFallback(
                            slice: slice,
                            cachePrefix: cachePrefix,
                            counter: &counter,
                            topSpacing: 0,
                            bottomSpacing: isLast ? 0 : defaultParagraphBottom
                        )
                    )
                } else {
                    appendNewlineIfNeeded(to: buffer)
                    let bottom: CGFloat = isLast ? 0 : defaultParagraphBottom
                    appendParagraph(
                        slice,
                        into: buffer,
                        baseSize: 15,
                        baseWeight: .regular,
                        lineSpacing: 15 * 0.28,
                        spacingBefore: 0,
                        spacingAfter: bottom,
                        firstLineIndent: 0,
                        headIndent: 0,
                        tabStops: nil,
                        textColor: config.textColor,
                        config: config,
                        includeAttachmentDescriptions: false
                    )
                    pendingBottomSpacing = bottom
                }

            case .header(let level):
                let scaleIdx = max(0, min(level - 1, headingScales.count - 1))
                let size = 15 * headingScales[scaleIdx]
                let top: CGFloat = isFirst ? 0 : (level <= 2 ? 12 : 8)
                let bottom: CGFloat = isLast ? 0 : 6
                if containsStructuredOnlyContent(slice) {
                    flushBuffer(isFinal: false)
                    blocks.append(
                        makeStructuredFallback(
                            slice: slice,
                            cachePrefix: cachePrefix,
                            counter: &counter,
                            topSpacing: top,
                            bottomSpacing: bottom
                        )
                    )
                } else {
                    let isFirstInBuffer = (buffer.length == 0)
                    appendNewlineIfNeeded(to: buffer)
                    appendParagraph(
                        slice,
                        into: buffer,
                        baseSize: size,
                        baseWeight: .semibold,
                        lineSpacing: size * 0.18,
                        spacingBefore: isFirstInBuffer ? 0 : top,
                        spacingAfter: bottom,
                        firstLineIndent: 0,
                        headIndent: 0,
                        tabStops: nil,
                        textColor: config.textColor,
                        config: config,
                        includeAttachmentDescriptions: false
                    )
                    if isFirstInBuffer && buffer.length > 0 {
                        pendingTopSpacing = top
                    }
                    pendingBottomSpacing = bottom
                }

            case .unorderedList:
                let bottom: CGFloat = isLast ? 0 : defaultParagraphBottom
                if canFlattenList(slice, listIntent: intent) {
                    appendFlattenedUnorderedList(
                        slice,
                        listIntent: intent,
                        into: buffer,
                        baseIndent: 0,
                        listDepth: listDepth,
                        listBottomSpacing: bottom,
                        textColor: config.textColor,
                        config: config,
                        includeAttachmentDescriptions: false
                    )
                    pendingBottomSpacing = bottom
                } else if parent == nil && containsStructuredOnlyContent(slice) {
                    flushBuffer(isFinal: false)
                    blocks.append(
                        makeStructuredFallback(
                            slice: slice,
                            cachePrefix: cachePrefix,
                            counter: &counter,
                            topSpacing: 0,
                            bottomSpacing: bottom
                        )
                    )
                } else {
                    flushBuffer(isFinal: false)
                    let itemGroups = DirectMarkdownBuilder.splitBlockRuns(in: slice, parent: intent)
                    var items: [[InlineMarkdownBlock]] = []
                    items.reserveCapacity(itemGroups.count)
                    for (itemIntent, itemRange) in itemGroups {
                        let children = extractBlocks(
                            in: slice[itemRange],
                            parent: itemIntent,
                            listDepth: listDepth + 1,
                            compactSpacing: true,
                            config: config,
                            cachePrefix: cachePrefix,
                            counter: &counter
                        )
                        if !children.isEmpty {
                            items.append(children)
                        }
                    }
                    if !items.isEmpty {
                        blocks.append(.unorderedList(depth: listDepth, items: items, bottomSpacing: bottom))
                    }
                }

            case .orderedList:
                let bottom: CGFloat = isLast ? 0 : defaultParagraphBottom
                if canFlattenList(slice, listIntent: intent) {
                    appendFlattenedOrderedList(
                        slice,
                        listIntent: intent,
                        into: buffer,
                        baseIndent: 0,
                        listDepth: listDepth,
                        listBottomSpacing: bottom,
                        textColor: config.textColor,
                        config: config,
                        includeAttachmentDescriptions: false
                    )
                    pendingBottomSpacing = bottom
                } else if parent == nil && containsStructuredOnlyContent(slice) {
                    flushBuffer(isFinal: false)
                    blocks.append(
                        makeStructuredFallback(
                            slice: slice,
                            cachePrefix: cachePrefix,
                            counter: &counter,
                            topSpacing: 0,
                            bottomSpacing: bottom
                        )
                    )
                } else {
                    flushBuffer(isFinal: false)
                    let itemGroups = DirectMarkdownBuilder.splitBlockRuns(in: slice, parent: intent)
                    var items: [InlineMarkdownBlock.OrderedItem] = []
                    items.reserveCapacity(itemGroups.count)
                    for (itemIntent, itemRange) in itemGroups {
                        let ordinal: Int = {
                            if case .listItem(let ord) = itemIntent?.kind { return ord }
                            return items.count + 1
                        }()
                        let children = extractBlocks(
                            in: slice[itemRange],
                            parent: itemIntent,
                            listDepth: listDepth + 1,
                            compactSpacing: true,
                            config: config,
                            cachePrefix: cachePrefix,
                            counter: &counter
                        )
                        if !children.isEmpty {
                            items.append(.init(ordinal: ordinal, blocks: children))
                        }
                    }
                    if !items.isEmpty {
                        blocks.append(.orderedList(items: items, bottomSpacing: bottom))
                    }
                }

            case .codeBlock(let languageHint):
                flushBuffer(isFinal: false)
                var code = String(slice.characters)
                if code.hasSuffix("\n") {
                    code.removeLast()
                }
                let lang = (languageHint ?? "").trimmedFast
                let codeKey = "\(cachePrefix)#c\(counter)"
                counter += 1
                let attrCode = SendableAttributedString(
                    buildCodeAttributed(code: code)
                )
                blocks.append(
                    .codeBlock(
                        key: codeKey,
                        language: lang.isEmpty ? "code" : lang,
                        code: code,
                        attributedCode: attrCode,
                        topSpacing: isFirst ? 0 : 4,
                        bottomSpacing: isLast ? 0 : 12
                    )
                )

            case .blockQuote:
                flushBuffer(isFinal: false)
                let top: CGFloat = isFirst ? 0 : 2
                let bottom: CGFloat = isLast ? 0 : 10
                if parent == nil && containsStructuredOnlyContent(slice) {
                    blocks.append(
                        makeStructuredFallback(
                            slice: slice,
                            cachePrefix: cachePrefix,
                            counter: &counter,
                            topSpacing: top,
                            bottomSpacing: bottom
                        )
                    )
                } else {
                    let quoteConfig = StyleConfig(
                        isUserBubble: config.isUserBubble,
                        textColor: config.quoteColor,
                        foregroundTag: "\(config.foregroundTag)q"
                    )
                    let children = extractBlocks(
                        in: slice,
                        parent: intent,
                        listDepth: listDepth,
                        compactSpacing: true,
                        config: quoteConfig,
                        cachePrefix: cachePrefix,
                        counter: &counter
                    )
                    if !children.isEmpty {
                        blocks.append(.blockQuote(children: children, topSpacing: top, bottomSpacing: bottom))
                    }
                }

            case .table(let columns):
                flushBuffer(isFinal: false)
                let top: CGFloat = isFirst ? 0 : 4
                let bottom: CGFloat = isLast ? 0 : 12
                if let tableData = buildTableData(
                    from: slice,
                    tableIntent: intent,
                    columns: columns,
                    isUserBubble: config.isUserBubble,
                    textColor: config.textColor,
                    foregroundTag: config.foregroundTag,
                    includeFlattened: true
                ) {
                    blocks.append(.table(table: tableData, topSpacing: top, bottomSpacing: bottom))
                } else {
                    blocks.append(
                        makeStructuredFallback(
                            slice: slice,
                            cachePrefix: cachePrefix,
                            counter: &counter,
                            topSpacing: top,
                            bottomSpacing: bottom
                        )
                    )
                }

            case .thematicBreak:
                flushBuffer(isFinal: false)
                blocks.append(.thematicBreak(verticalPadding: isLast ? 4 : 10))

            default:
                flushBuffer(isFinal: false)
                blocks.append(
                    makeStructuredFallback(
                        slice: slice,
                        cachePrefix: cachePrefix,
                        counter: &counter,
                        topSpacing: isFirst ? 0 : 4,
                        bottomSpacing: isLast ? 0 : 12
                    )
                )
            }
        }

        flushBuffer(isFinal: true)
        return blocks
    }

    private static func makeStructuredFallback(
        slice: AttributedSubstring,
        cachePrefix: String,
        counter: inout Int,
        topSpacing: CGFloat,
        bottomSpacing: CGFloat
    ) -> InlineMarkdownBlock {
        let key = "\(cachePrefix)#s\(counter)"
        counter += 1
        let prepared = PreparedMarkdown(
            source: key,
            value: AttributedString(slice),
            directBlocks: nil,
            hasUserVariant: true
        )
        let plain = extractPlainText(from: slice)
        return .structuredFallback(
            key: key,
            prepared: prepared,
            plainFallback: plain,
            topSpacing: topSpacing,
            bottomSpacing: bottomSpacing
        )
    }

    private static func extractPlainText(from slice: AttributedSubstring) -> String {
        var out = ""
        for run in slice.runs {
            if let attachment = run.textual.attachment {
                out.append(attachment.description)
            } else {
                out.append(contentsOf: slice[run.range].characters)
            }
        }
        return out
    }

    private static func makeFont(
        size: CGFloat,
        weight: UIFont.Weight,
        monospaced: Bool,
        italic: Bool,
        monospacedDigits: Bool = false
    ) -> UIFont {
        let base: UIFont = monospaced
            ? .monospacedSystemFont(ofSize: size, weight: weight)
            : (monospacedDigits
                ? .monospacedDigitSystemFont(ofSize: size, weight: weight)
                : .systemFont(ofSize: size, weight: weight))
        guard italic else { return base }
        var traits = base.fontDescriptor.symbolicTraits
        traits.insert(.traitItalic)
        if let descriptor = base.fontDescriptor.withSymbolicTraits(traits) {
            return UIFont(descriptor: descriptor, size: size)
        }
        return base
    }

    private static func appendNewlineIfNeeded(to output: NSMutableAttributedString) {
        let len = output.length
        guard len > 0, output.mutableString.character(at: len - 1) != 0x0A else { return }
        // Preserve the preceding run's font and paragraph style on the terminating newline:
        // an unstyled "\n" defaults to 12pt Helvetica in TextKit 1, which collapses pure-CJK
        // line fragments to a ~11pt baseline and clips the top of larger headings.
        var attrs: [NSAttributedString.Key: Any] = [:]
        if let font = output.attribute(.font, at: len - 1, effectiveRange: nil) {
            attrs[.font] = font
        }
        if let style = output.attribute(.paragraphStyle, at: len - 1, effectiveRange: nil) {
            attrs[.paragraphStyle] = style
        }
        output.append(NSAttributedString(string: "\n", attributes: attrs))
    }

    private static func zeroTrailingParagraphSpacing(in output: NSMutableAttributedString) {
        let len = output.length
        guard len > 0 else { return }
        let str = output.mutableString
        let lastNewline = str.range(of: "\n", options: .backwards)
        let start = (lastNewline.location == NSNotFound) ? 0 : min(len, lastNewline.location + 1)
        guard start < len else { return }
        let range = NSRange(location: start, length: len - start)
        output.enumerateAttribute(.paragraphStyle, in: range, options: []) { value, subRange, _ in
            guard let style = value as? NSParagraphStyle, style.paragraphSpacing != 0 else { return }
            let mutable = style.mutableCopy() as! NSMutableParagraphStyle
            mutable.paragraphSpacing = 0
            output.addAttribute(.paragraphStyle, value: mutable, range: subRange)
        }
    }

    private static func markerAdvanceWidth(_ text: String, font: UIFont) -> CGFloat {
        let line = CTLineCreateWithAttributedString(
            NSAttributedString(string: text, attributes: [.font: font])
        )
        return CGFloat(CTLineGetTypographicBounds(line, nil, nil, nil))
    }

    private static func listContentIndent(
        baseIndent: CGFloat,
        minimumColumnWidth: CGFloat,
        markerText: String,
        markerFont: UIFont
    ) -> CGFloat {
        let measured = ceil(markerAdvanceWidth(markerText, font: markerFont)) + 6
        return baseIndent + max(minimumColumnWidth, measured)
    }

    private static func appendParagraph(
        _ slice: AttributedSubstring,
        into output: NSMutableAttributedString,
        baseSize: CGFloat,
        baseWeight: UIFont.Weight,
        lineSpacing: CGFloat,
        spacingBefore: CGFloat,
        spacingAfter: CGFloat,
        firstLineIndent: CGFloat,
        headIndent: CGFloat,
        tabStops: [NSTextTab]?,
        marker: (text: String, font: UIFont)? = nil,
        textColor: UIColor,
        config: StyleConfig,
        includeAttachmentDescriptions: Bool
    ) {
        let startLocation = output.length

        var effectiveHeadIndent = headIndent
        var effectiveTabStops = tabStops
        if let marker {
            // Ensure the tab stop stays strictly beyond the marker's rendered width so
            // TextKit 1 never wraps `\t` onto a blank line when a glyph exceeds the column.
            let minTabLocation = firstLineIndent + ceil(markerAdvanceWidth(marker.text, font: marker.font)) + 4
            if minTabLocation > effectiveHeadIndent {
                effectiveHeadIndent = minTabLocation
                effectiveTabStops = [NSTextTab(textAlignment: .left, location: effectiveHeadIndent)]
            }
        }

        let finalStyle = NSMutableParagraphStyle()
        finalStyle.lineSpacing = lineSpacing
        finalStyle.paragraphSpacingBefore = spacingBefore
        finalStyle.paragraphSpacing = spacingAfter
        finalStyle.firstLineHeadIndent = firstLineIndent
        finalStyle.headIndent = effectiveHeadIndent
        if let effectiveTabStops {
            finalStyle.tabStops = effectiveTabStops
        }

        if let marker {
            output.append(
                NSAttributedString(
                    string: "\(marker.text)\t",
                    attributes: [
                        .font: marker.font,
                        .foregroundColor: textColor,
                        .paragraphStyle: finalStyle,
                    ]
                )
            )
        }

        appendInline(
            slice,
            into: output,
            baseSize: baseSize,
            baseWeight: baseWeight,
            defaultColor: textColor,
            paragraphStyle: finalStyle,
            config: config,
            includeAttachmentDescriptions: includeAttachmentDescriptions
        )

        // If the paragraph contains hard line breaks (`\n`), apply `paragraphSpacing` only after
        // the last hard-broken line and `paragraphSpacingBefore` / `firstLineHeadIndent` only on
        // the first line so hard breaks match SwiftUI `Text` spacing while still copying clean `\n`.
        let addedLength = output.length - startLocation
        guard addedLength > 0 else { return }
        let addedRange = NSRange(location: startLocation, length: addedLength)
        let firstBreak = output.mutableString.range(of: "\n", options: [], range: addedRange)
        guard firstBreak.location != NSNotFound else { return }
        let lastBreak = output.mutableString.range(of: "\n", options: .backwards, range: addedRange)

        let firstLineStyle = finalStyle.mutableCopy() as! NSMutableParagraphStyle
        firstLineStyle.paragraphSpacing = 0
        output.addAttribute(
            .paragraphStyle,
            value: firstLineStyle,
            range: NSRange(location: startLocation, length: firstBreak.location - startLocation + 1)
        )

        let middleStart = firstBreak.location + 1
        let lastLineStart = lastBreak.location + 1
        if middleStart < lastLineStart {
            let middleStyle = finalStyle.mutableCopy() as! NSMutableParagraphStyle
            middleStyle.paragraphSpacingBefore = 0
            middleStyle.paragraphSpacing = 0
            middleStyle.firstLineHeadIndent = effectiveHeadIndent
            output.addAttribute(
                .paragraphStyle,
                value: middleStyle,
                range: NSRange(location: middleStart, length: lastLineStart - middleStart)
            )
        }

        if lastLineStart < startLocation + addedLength {
            let tailStyle = finalStyle.mutableCopy() as! NSMutableParagraphStyle
            tailStyle.paragraphSpacingBefore = 0
            tailStyle.firstLineHeadIndent = effectiveHeadIndent
            output.addAttribute(
                .paragraphStyle,
                value: tailStyle,
                range: NSRange(location: lastLineStart, length: startLocation + addedLength - lastLineStart)
            )
        }
    }

    private static func appendFlattenedUnorderedList(
        _ slice: AttributedSubstring,
        listIntent: PresentationIntent.IntentType?,
        into output: NSMutableAttributedString,
        baseIndent: CGFloat,
        listDepth: Int,
        listBottomSpacing: CGFloat,
        textColor: UIColor,
        config: StyleConfig,
        includeAttachmentDescriptions: Bool
    ) {
        let bullet = MarkdownListBullets.symbol(forDepth: listDepth)
        let itemGroups = DirectMarkdownBuilder.splitBlockRuns(in: slice, parent: listIntent)
        let markerFont = UIFont.systemFont(ofSize: 15, weight: .regular)
        let contentIndent = listContentIndent(
            baseIndent: baseIndent,
            minimumColumnWidth: 19,
            markerText: bullet,
            markerFont: markerFont
        )
        for (idx, (itemIntent, itemRange)) in itemGroups.enumerated() {
            let isLastItem = (idx == itemGroups.count - 1)
            appendFlattenedListItem(
                slice[itemRange],
                itemIntent: itemIntent,
                into: output,
                marker: (bullet, markerFont),
                markerIndent: baseIndent,
                contentIndent: contentIndent,
                listDepth: listDepth + 1,
                trailingSpacing: isLastItem ? listBottomSpacing : 5,
                textColor: textColor,
                config: config,
                includeAttachmentDescriptions: includeAttachmentDescriptions
            )
        }
    }

    private static func appendFlattenedOrderedList(
        _ slice: AttributedSubstring,
        listIntent: PresentationIntent.IntentType?,
        into output: NSMutableAttributedString,
        baseIndent: CGFloat,
        listDepth: Int,
        listBottomSpacing: CGFloat,
        textColor: UIColor,
        config: StyleConfig,
        includeAttachmentDescriptions: Bool
    ) {
        let itemGroups = DirectMarkdownBuilder.splitBlockRuns(in: slice, parent: listIntent)
        let maxOrd = itemGroups.enumerated().map { idx, pair -> Int in
            if case .listItem(let ord) = pair.intent?.kind { return ord }
            return idx + 1
        }.max() ?? 1
        let digits = max(1, String(maxOrd).count)
        let markerWidth = max(18, CGFloat(digits) * 8.8 + 6)
        let markerFont = UIFont.monospacedDigitSystemFont(ofSize: 15, weight: .regular)
        let contentIndent = listContentIndent(
            baseIndent: baseIndent,
            minimumColumnWidth: markerWidth + 7,
            markerText: "\(maxOrd).",
            markerFont: markerFont
        )
        for (idx, (itemIntent, itemRange)) in itemGroups.enumerated() {
            let isLastItem = (idx == itemGroups.count - 1)
            let ord: Int = {
                if case .listItem(let value) = itemIntent?.kind { return value }
                return idx + 1
            }()
            appendFlattenedListItem(
                slice[itemRange],
                itemIntent: itemIntent,
                into: output,
                marker: ("\(ord).", markerFont),
                markerIndent: baseIndent,
                contentIndent: contentIndent,
                listDepth: listDepth + 1,
                trailingSpacing: isLastItem ? listBottomSpacing : 5,
                textColor: textColor,
                config: config,
                includeAttachmentDescriptions: includeAttachmentDescriptions
            )
        }
    }

    private static func appendFlattenedListItem(
        _ slice: AttributedSubstring,
        itemIntent: PresentationIntent.IntentType?,
        into output: NSMutableAttributedString,
        marker: (text: String, font: UIFont),
        markerIndent: CGFloat,
        contentIndent: CGFloat,
        listDepth: Int,
        trailingSpacing: CGFloat,
        textColor: UIColor,
        config: StyleConfig,
        includeAttachmentDescriptions: Bool
    ) {
        let children = DirectMarkdownBuilder.splitBlockRuns(in: slice, parent: itemIntent)
        var pendingMarker: (text: String, font: UIFont)? = marker
        let tabs = [NSTextTab(textAlignment: .left, location: contentIndent)]

        for (idx, (childIntent, childRange)) in children.enumerated() {
            let isLastChild = (idx == children.count - 1)
            let childSlice = slice[childRange]
            let bottom = isLastChild ? trailingSpacing : 6

            switch childIntent?.kind {
            case .paragraph, nil:
                appendNewlineIfNeeded(to: output)
                let currentMarker = pendingMarker
                pendingMarker = nil
                appendParagraph(
                    childSlice,
                    into: output,
                    baseSize: 15,
                    baseWeight: .regular,
                    lineSpacing: 15 * 0.28,
                    spacingBefore: 0,
                    spacingAfter: bottom,
                    firstLineIndent: currentMarker != nil ? markerIndent : contentIndent,
                    headIndent: contentIndent,
                    tabStops: currentMarker != nil ? tabs : nil,
                    marker: currentMarker,
                    textColor: textColor,
                    config: config,
                    includeAttachmentDescriptions: includeAttachmentDescriptions
                )

            case .header(let level):
                appendNewlineIfNeeded(to: output)
                let scaleIdx = max(0, min(level - 1, headingScales.count - 1))
                let size = 15 * headingScales[scaleIdx]
                let currentMarker = pendingMarker
                pendingMarker = nil
                appendParagraph(
                    childSlice,
                    into: output,
                    baseSize: size,
                    baseWeight: .semibold,
                    lineSpacing: size * 0.18,
                    spacingBefore: idx == 0 ? 0 : (level <= 2 ? 12 : 8),
                    spacingAfter: bottom,
                    firstLineIndent: currentMarker != nil ? markerIndent : contentIndent,
                    headIndent: contentIndent,
                    tabStops: currentMarker != nil ? tabs : nil,
                    marker: currentMarker,
                    textColor: textColor,
                    config: config,
                    includeAttachmentDescriptions: includeAttachmentDescriptions
                )

            case .unorderedList:
                appendFlattenedUnorderedList(
                    childSlice,
                    listIntent: childIntent,
                    into: output,
                    baseIndent: contentIndent,
                    listDepth: listDepth,
                    listBottomSpacing: bottom,
                    textColor: textColor,
                    config: config,
                    includeAttachmentDescriptions: includeAttachmentDescriptions
                )

            case .orderedList:
                appendFlattenedOrderedList(
                    childSlice,
                    listIntent: childIntent,
                    into: output,
                    baseIndent: contentIndent,
                    listDepth: listDepth,
                    listBottomSpacing: bottom,
                    textColor: textColor,
                    config: config,
                    includeAttachmentDescriptions: includeAttachmentDescriptions
                )

            default:
                appendNewlineIfNeeded(to: output)
                let currentMarker = pendingMarker
                pendingMarker = nil
                appendParagraph(
                    childSlice,
                    into: output,
                    baseSize: 15,
                    baseWeight: .regular,
                    lineSpacing: 15 * 0.28,
                    spacingBefore: 0,
                    spacingAfter: bottom,
                    firstLineIndent: currentMarker != nil ? markerIndent : contentIndent,
                    headIndent: contentIndent,
                    tabStops: currentMarker != nil ? tabs : nil,
                    marker: currentMarker,
                    textColor: textColor,
                    config: config,
                    includeAttachmentDescriptions: includeAttachmentDescriptions
                )
            }
        }
    }

    private static func appendInline(
        _ slice: AttributedSubstring,
        into output: NSMutableAttributedString,
        baseSize: CGFloat,
        baseWeight: UIFont.Weight,
        defaultColor: UIColor,
        paragraphStyle: NSParagraphStyle,
        config: StyleConfig,
        includeAttachmentDescriptions: Bool,
        monospacedDigits: Bool = false,
        linkAttributeKey: NSAttributedString.Key = .link
    ) {
        for run in slice.runs {
            let chunk: String
            if includeAttachmentDescriptions, let attachment = run.textual.attachment {
                chunk = attachment.description
            } else {
                chunk = String(slice[run.range].characters)
            }
            guard !chunk.isEmpty else { continue }
            var size = baseSize
            var weight = baseWeight
            var isMonospaced = false
            var isItalic = false
            var attrs: [NSAttributedString.Key: Any] = [
                .foregroundColor: defaultColor,
                .paragraphStyle: paragraphStyle,
            ]

            if let intent = run.inlinePresentationIntent {
                if intent.contains(.code) {
                    size = baseSize * 0.88
                    isMonospaced = true
                    attrs[.backgroundColor] = config.inlineCodeBg
                }
                if intent.contains(.stronglyEmphasized) {
                    weight = .semibold
                }
                if intent.contains(.emphasized) {
                    isItalic = true
                }
                if intent.contains(.strikethrough) {
                    attrs[.strikethroughStyle] = NSUnderlineStyle.single.rawValue
                }
            }

            attrs[.font] = makeFont(
                size: size,
                weight: weight,
                monospaced: isMonospaced,
                italic: isItalic,
                monospacedDigits: monospacedDigits
            )

            if let url = run.link {
                attrs[linkAttributeKey] = url
                attrs[.foregroundColor] = config.linkColor
            }

            output.append(NSAttributedString(string: chunk, attributes: attrs))
        }
    }

    private static func appendFlattenedFallbackBlocks(
        from content: AttributedSubstring,
        parent: PresentationIntent.IntentType?,
        into output: NSMutableAttributedString,
        baseIndent: CGFloat,
        listDepth: Int,
        textColor: UIColor,
        compactSpacing: Bool,
        config: StyleConfig,
        leadingMarker: (text: String, font: UIFont, markerIndent: CGFloat)? = nil
    ) {
        let groups = DirectMarkdownBuilder.splitBlockRuns(in: content, parent: parent)
        var pendingMarker = leadingMarker

        for (intent, range) in groups {
            let slice = content[range]
            switch intent?.kind {
            case .paragraph, nil:
                appendNewlineIfNeeded(to: output)
                let currentMarker = pendingMarker
                pendingMarker = nil
                let tabs = currentMarker != nil ? [NSTextTab(textAlignment: .left, location: baseIndent)] : nil
                appendParagraph(
                    slice,
                    into: output,
                    baseSize: 15,
                    baseWeight: .regular,
                    lineSpacing: 15 * 0.28,
                    spacingBefore: 0,
                    spacingAfter: compactSpacing ? 6 : 10,
                    firstLineIndent: currentMarker?.markerIndent ?? baseIndent,
                    headIndent: baseIndent,
                    tabStops: tabs,
                    marker: currentMarker.map { ($0.text, $0.font) },
                    textColor: textColor,
                    config: config,
                    includeAttachmentDescriptions: true
                )

            case .header(let level):
                appendNewlineIfNeeded(to: output)
                let idx = max(0, min(level - 1, headingScales.count - 1))
                let size = 15 * headingScales[idx]
                pendingMarker = nil
                appendParagraph(
                    slice,
                    into: output,
                    baseSize: size,
                    baseWeight: .semibold,
                    lineSpacing: size * 0.18,
                    spacingBefore: output.length == 0 ? 0 : (level <= 2 ? 10 : 6),
                    spacingAfter: 6,
                    firstLineIndent: baseIndent,
                    headIndent: baseIndent,
                    tabStops: nil,
                    textColor: textColor,
                    config: config,
                    includeAttachmentDescriptions: true
                )

            case .codeBlock:
                appendNewlineIfNeeded(to: output)
                var code = String(slice.characters)
                if code.hasSuffix("\n") { code.removeLast() }
                let style = NSMutableParagraphStyle()
                style.lineSpacing = 13 * 0.24
                style.paragraphSpacing = 10
                style.firstLineHeadIndent = baseIndent + 10
                style.headIndent = baseIndent + 10
                style.tailIndent = -10
                pendingMarker = nil
                output.append(
                    NSAttributedString(
                        string: code,
                        attributes: [
                            .font: UIFont.monospacedSystemFont(ofSize: 13, weight: .regular),
                            .foregroundColor: textColor,
                            .backgroundColor: config.isUserBubble ? config.inlineCodeBg : codeBlockBg,
                            .paragraphStyle: style,
                        ]
                    )
                )

            case .blockQuote:
                appendFlattenedFallbackBlocks(
                    from: slice,
                    parent: intent,
                    into: output,
                    baseIndent: baseIndent + 14,
                    listDepth: listDepth,
                    textColor: config.quoteColor,
                    compactSpacing: true,
                    config: config
                )

            case .unorderedList:
                let bullet = MarkdownListBullets.symbol(forDepth: listDepth)
                let itemGroups = DirectMarkdownBuilder.splitBlockRuns(in: slice, parent: intent)
                let markerFont = UIFont.systemFont(ofSize: 15, weight: .regular)
                let contentIndent = listContentIndent(
                    baseIndent: baseIndent,
                    minimumColumnWidth: 19,
                    markerText: bullet,
                    markerFont: markerFont
                )
                for (itemIntent, itemRange) in itemGroups {
                    appendFlattenedFallbackBlocks(
                        from: slice[itemRange],
                        parent: itemIntent,
                        into: output,
                        baseIndent: contentIndent,
                        listDepth: listDepth + 1,
                        textColor: textColor,
                        compactSpacing: true,
                        config: config,
                        leadingMarker: (bullet, markerFont, baseIndent)
                    )
                }

            case .orderedList:
                let itemGroups = DirectMarkdownBuilder.splitBlockRuns(in: slice, parent: intent)
                let maxOrd = itemGroups.enumerated().map { idx, pair -> Int in
                    if case .listItem(let ord) = pair.intent?.kind { return ord }
                    return idx + 1
                }.max() ?? 1
                let digits = max(1, String(maxOrd).count)
                let markerWidth = max(18, CGFloat(digits) * 8.8 + 6)
                let markerFont = UIFont.monospacedDigitSystemFont(ofSize: 15, weight: .regular)
                let contentIndent = listContentIndent(
                    baseIndent: baseIndent,
                    minimumColumnWidth: markerWidth + 7,
                    markerText: "\(maxOrd).",
                    markerFont: markerFont
                )
                for (idx, (itemIntent, itemRange)) in itemGroups.enumerated() {
                    let ord: Int = {
                        if case .listItem(let value) = itemIntent?.kind { return value }
                        return idx + 1
                    }()
                    appendFlattenedFallbackBlocks(
                        from: slice[itemRange],
                        parent: itemIntent,
                        into: output,
                        baseIndent: contentIndent,
                        listDepth: listDepth + 1,
                        textColor: textColor,
                        compactSpacing: true,
                        config: config,
                        leadingMarker: ("\(ord).", markerFont, baseIndent)
                    )
                }

            case .table:
                let rows = DirectMarkdownBuilder.splitBlockRuns(in: slice, parent: intent)
                for (rowIntent, rowRange) in rows {
                    appendNewlineIfNeeded(to: output)
                    let isHeader: Bool = {
                        if case .tableHeaderRow = rowIntent?.kind { return true }
                        return false
                    }()
                    let style = NSMutableParagraphStyle()
                    style.lineSpacing = 13.5 * 0.24
                    style.paragraphSpacing = isHeader ? 6 : 4
                    style.firstLineHeadIndent = baseIndent
                    style.headIndent = baseIndent
                    let rowSlice = slice[rowRange]
                    let cells = DirectMarkdownBuilder.splitBlockRuns(in: rowSlice, parent: rowIntent)
                    for (cellIdx, (_, cellRange)) in cells.enumerated() {
                        if cellIdx > 0 {
                            output.append(
                                NSAttributedString(
                                    string: "  |  ",
                                    attributes: [
                                        .font: UIFont.systemFont(ofSize: 13.5, weight: .regular),
                                        .foregroundColor: config.isUserBubble ? config.quoteColor : tertiaryColor,
                                        .paragraphStyle: style,
                                    ]
                                )
                            )
                        }
                        appendInline(
                            rowSlice[cellRange],
                            into: output,
                            baseSize: 13.5,
                            baseWeight: isHeader ? .semibold : .regular,
                            defaultColor: textColor,
                            paragraphStyle: style,
                            config: config,
                            includeAttachmentDescriptions: true
                        )
                    }
                }

            case .thematicBreak:
                appendNewlineIfNeeded(to: output)
                let style = NSMutableParagraphStyle()
                style.paragraphSpacingBefore = 4
                style.paragraphSpacing = 8
                style.firstLineHeadIndent = baseIndent
                output.append(
                    NSAttributedString(
                        string: "──────────",
                        attributes: [
                            .font: UIFont.systemFont(ofSize: 13),
                            .foregroundColor: config.isUserBubble ? config.quoteColor : tertiaryColor,
                            .paragraphStyle: style,
                        ]
                    )
                )

            default:
                appendNewlineIfNeeded(to: output)
                appendParagraph(
                    slice,
                    into: output,
                    baseSize: 15,
                    baseWeight: .regular,
                    lineSpacing: 15 * 0.28,
                    spacingBefore: 0,
                    spacingAfter: compactSpacing ? 6 : 10,
                    firstLineIndent: baseIndent,
                    headIndent: baseIndent,
                    tabStops: nil,
                    textColor: textColor,
                    config: config,
                    includeAttachmentDescriptions: true
                )
            }
        }
    }
}

// MARK: - Inline Non-Scrolling UITextView, Reuse Pool & Global Size Cache

@MainActor
private final class InlineTextSizeCache {
    static let shared = InlineTextSizeCache()
    private let cache = BoundedLRUCache<CGSize>(countLimit: 1200, totalCostLimit: 128 * 1024)

    private init() {}

    func size(for key: String) -> CGSize? {
        cache.get(key)
    }

    func record(_ size: CGSize, for key: String) {
        guard size.width >= 0, size.height >= 0 else { return }
        cache.set(key, value: size, cost: 64)
    }

    func clear() {
        cache.removeAll()
    }
}

@MainActor
final class InlineSelectableTextViewPool {
    static let shared = InlineSelectableTextViewPool()
    private var pool: [InlineSelectableUITextView] = []
    private let maxPoolSize = 48
    private weak var activeFirstResponder: UITextView?
    private(set) var embeddedFallbackCount: Int = 0

    var hasEmbeddedFallbackPresent: Bool { embeddedFallbackCount > 0 }

    private init() {}

    func registerFirstResponder(_ textView: UITextView) {
        activeFirstResponder = textView
    }

    func unregisterFirstResponder(_ textView: UITextView) {
        if activeFirstResponder === textView {
            activeFirstResponder = nil
        }
    }

    func registerEmbeddedFallback() {
        embeddedFallbackCount += 1
    }

    func unregisterEmbeddedFallback() {
        embeddedFallbackCount = max(0, embeddedFallbackCount - 1)
    }

    @discardableResult
    func resignEmptyFirstResponderIfNeeded() -> Bool {
        guard let tv = activeFirstResponder else { return false }
        guard tv.isFirstResponder else {
            activeFirstResponder = nil
            return false
        }
        guard !tv.isEditable, tv.selectedRange.length == 0 else { return false }
        _ = tv.resignFirstResponder()
        return true
    }

    fileprivate func dequeue() -> InlineSelectableUITextView {
        if let reused = pool.popLast() {
            return reused
        }
        // Use TextKit 1 (`NSLayoutManager`) with non-contiguous layout for read-only timeline
        // bubbles: avoids TextKit 2's per-paragraph `_UITextLayoutFragmentView` layer overhead
        // and cuts scroll CPU & physical memory while preserving full iOS 17+ `UITextItem`
        // live webpage previews, file link menus, selection handles, and edit menus.
        let storage = NSTextStorage()
        let layoutManager = NSLayoutManager()
        layoutManager.allowsNonContiguousLayout = true
        let container = NSTextContainer(size: CGSize(width: 0, height: CGFloat.greatestFiniteMagnitude))
        layoutManager.addTextContainer(container)
        storage.addLayoutManager(layoutManager)
        let textView = InlineSelectableUITextView(frame: .zero, textContainer: container)
        textView.isEditable = false
        textView.isSelectable = true
        textView.isScrollEnabled = false
        textView.showsVerticalScrollIndicator = false
        textView.showsHorizontalScrollIndicator = false
        textView.contentInsetAdjustmentBehavior = .never
        textView.backgroundColor = .clear
        textView.isOpaque = false
        textView.clipsToBounds = false
        textView.textContainerInset = .zero
        textView.textContainer.lineFragmentPadding = 0
        textView.adjustsFontForContentSizeCategory = false
        textView.dataDetectorTypes = []
        textView.autocorrectionType = .no
        textView.spellCheckingType = .no
        textView.smartQuotesType = .no
        textView.smartDashesType = .no
        textView.smartInsertDeleteType = .no
        textView.isFindInteractionEnabled = false
        textView.writingToolsBehavior = .none
        textView.textDragInteraction?.isEnabled = false
        textView.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        textView.setContentHuggingPriority(.required, for: .vertical)
        return textView
    }

    fileprivate func recycle(_ textView: InlineSelectableUITextView) {
        unregisterFirstResponder(textView)
        textView.onMoveToWindow = nil
        textView.onDidResignFirstResponder = nil
        textView.delegate = nil
        textView.prepareForPoolReuse()
        guard pool.count < maxPoolSize else {
            textView.attributedText = nil
            textView.currentContentKey = ""
            return
        }
        if (textView.attributedText?.length ?? 0) > 4000 {
            textView.attributedText = nil
            textView.currentContentKey = ""
        }
        pool.append(textView)
    }

    func clear() {
        for tv in pool {
            tv.attributedText = nil
            tv.currentContentKey = ""
        }
        pool.removeAll(keepingCapacity: false)
    }
}

/// Shared scroll-safety guard for non-editable `UITextView` and `UITextInteraction` surfaces
/// hosted inside vertical/horizontal scroll containers (`UICollectionView` / `ScrollView`).
///
/// UIKit's default non-editable `UITextInteraction` installs both `UITapAndAHalfRecognizer`
/// (`allowableMovement = 60pt`, `minimumFinalPressDuration = 0.15s`) and a 2-tap
/// `UITextTapRecognizer` (`doubleTapInUneditable:`) with no failure dependency on ancestor
/// scroll views. Stopping scroll deceleration or performing consecutive scroll touches can
/// trip either recognizer without any long-press, locking the finger into range-adjustment
/// drag selection (`UITextRangeAdjustmentGestureRecognizer.shouldBeRequiredToFail(by:)`).
/// Disabling those two non-long-press triggers and gating loupe refinement on scroll stillness
/// eliminates accidental selection while preserving explicit long-press selection, grabber
/// handle dragging, copy/edit menus, link taps (with zero double-tap delay), and link previews.
@MainActor
enum InlineTextSelectionScrollGuard {
    struct ScrollOffsetSnapshot {
        weak var scrollView: UIScrollView?
        let offset: CGPoint
    }

    static func isAccidentalScrollSelectionGesture(_ gesture: UIGestureRecognizer) -> Bool {
        if let name = gesture.name {
            if name == "UITextInteractionNameTapAndAHalf" || name == "UITextInteractionNameDoubleTap" {
                return true
            }
        }
        if let tap = gesture as? UITapGestureRecognizer,
           tap.numberOfTapsRequired >= 2,
           gesture.delegate is UITextInteraction {
            return true
        }
        if !(gesture is UITapGestureRecognizer),
           !(gesture is UILongPressGestureRecognizer),
           !(gesture is UIPanGestureRecognizer),
           gesture.delegate is UITextInteraction {
            return true
        }
        return false
    }

    static func disableAccidentalScrollSelectionGestures(in view: UIView) {
        for interaction in view.interactions {
            guard let textInteraction = interaction as? UITextInteraction else { continue }
            for gesture in textInteraction.gesturesForFailureRequirements {
                if isAccidentalScrollSelectionGesture(gesture) && gesture.isEnabled {
                    gesture.isEnabled = false
                }
            }
        }
        for gesture in view.gestureRecognizers ?? [] {
            if isAccidentalScrollSelectionGesture(gesture) && gesture.isEnabled {
                gesture.isEnabled = false
            }
        }
    }

    static func disableAccidentalScrollSelectionGesturesRecursively(in root: UIView) {
        if root is UITextField {
            return
        }
        if let textView = root as? UITextView, textView.isEditable {
            return
        }
        if root is UITextInput {
            disableAccidentalScrollSelectionGestures(in: root)
        }
        for subview in root.subviews {
            disableAccidentalScrollSelectionGesturesRecursively(in: subview)
        }
    }

    static func enclosingScrollViews(of view: UIView) -> [UIScrollView] {
        var result: [UIScrollView] = []
        var current = view.superview
        while let candidate = current {
            if let scrollView = candidate as? UIScrollView {
                result.append(scrollView)
            }
            current = candidate.superview
        }
        return result
    }

    static func isScrollViewActivelyMoving(_ scrollView: UIScrollView) -> Bool {
        if scrollView.isDragging || scrollView.isDecelerating {
            return true
        }
        let panState = scrollView.panGestureRecognizer.state
        return panState == .began || panState == .changed
    }

    static func isAnyEnclosingScrollViewMoving(of view: UIView) -> Bool {
        var current = view.superview
        while let candidate = current {
            if let scrollView = candidate as? UIScrollView, isScrollViewActivelyMoving(scrollView) {
                return true
            }
            current = candidate.superview
        }
        return false
    }

    static func snapshotOffsets(of scrollViews: [UIScrollView]) -> [ScrollOffsetSnapshot] {
        scrollViews.map { ScrollOffsetSnapshot(scrollView: $0, offset: $0.contentOffset) }
    }

    static func hasAnySnapshotMoved(_ snapshots: [ScrollOffsetSnapshot], threshold: CGFloat = 2.0) -> Bool {
        for snap in snapshots {
            guard let sv = snap.scrollView else { continue }
            if abs(sv.contentOffset.x - snap.offset.x) > threshold
                || abs(sv.contentOffset.y - snap.offset.y) > threshold {
                return true
            }
        }
        return false
    }
}

/// Zero-hit-test modifier that disables accidental `UITapAndAHalf` / double-tap selection
/// recognizers on embedded non-editable `UITextInput` views (such as `Textual`'s
/// `UITextInteractionView`) inside scroll containers without intercepting any touches.
extension View {
    func hardenEmbeddedTextSelectionForScrolling() -> some View {
        background(EmbeddedTextSelectionHardenerView())
    }
}

private struct EmbeddedTextSelectionHardenerView: UIViewRepresentable {
    func makeUIView(context: Context) -> HardenerAnchorView {
        HardenerAnchorView()
    }

    func updateUIView(_ uiView: HardenerAnchorView, context: Context) {
        uiView.scheduleHarden()
    }

    final class HardenerAnchorView: UIView {
        private var hardenScheduled = false
        private var isRegisteredFallback = false
        private weak var lastHardenedContainer: UIView?
        private var lastHardenedSize: CGSize = .zero

        override init(frame: CGRect) {
            super.init(frame: frame)
            backgroundColor = .clear
            isOpaque = false
            isUserInteractionEnabled = false
        }

        required init?(coder: NSCoder) {
            fatalError("init(coder:) has not been implemented")
        }

        deinit {
            if isRegisteredFallback {
                Task { @MainActor in
                    InlineSelectableTextViewPool.shared.unregisterEmbeddedFallback()
                }
            }
        }

        override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
            nil
        }

        override func didMoveToWindow() {
            super.didMoveToWindow()
            if window != nil {
                if !isRegisteredFallback {
                    isRegisteredFallback = true
                    InlineSelectableTextViewPool.shared.registerEmbeddedFallback()
                }
                lastHardenedContainer = nil
                scheduleHarden(force: true)
            } else {
                if isRegisteredFallback {
                    isRegisteredFallback = false
                    InlineSelectableTextViewPool.shared.unregisterEmbeddedFallback()
                }
                lastHardenedContainer = nil
            }
        }

        override func layoutSubviews() {
            super.layoutSubviews()
            if window != nil, abs(bounds.size.width - lastHardenedSize.width) > 0.5 || abs(bounds.size.height - lastHardenedSize.height) > 0.5 {
                scheduleHarden(force: false)
            }
        }

        func scheduleHarden(force: Bool = false) {
            guard window != nil, !hardenScheduled else { return }
            if !force, let container = resolveScanRoot(), container === lastHardenedContainer,
               abs(bounds.size.width - lastHardenedSize.width) <= 0.5,
               abs(bounds.size.height - lastHardenedSize.height) <= 0.5 {
                return
            }
            hardenScheduled = true
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.hardenScheduled = false
                guard self.window != nil, let container = self.resolveScanRoot() else { return }
                self.lastHardenedContainer = container
                self.lastHardenedSize = self.bounds.size
                InlineTextSelectionScrollGuard.disableAccidentalScrollSelectionGesturesRecursively(in: container)
            }
        }

        private func resolveScanRoot() -> UIView? {
            var current = superview
            var fallback = superview
            while let candidate = current, !(candidate is UIWindow) {
                if candidate is UIScrollView || candidate is UICollectionViewCell || candidate is UITableViewCell {
                    return candidate
                }
                fallback = candidate
                current = candidate.superview
            }
            return fallback
        }
    }
}

private final class InlineSelectableUITextView: UITextView, UITextInteractionDelegate {
    var linkColorProvider: UIColor = UIColor(LeverTheme.syncBlue)
    var currentContentKey: String = ""
    var lastThemeIsUserBubble: Bool?
    var lastWrapsLines: Bool?
    var onMoveToWindow: (() -> Void)?
    var onDidResignFirstResponder: (() -> Void)?

    private var lastTouchEventTimestamp: TimeInterval = -1
    private var touchStartedDuringScroll = false
    private var touchStartScrollOffsets: [InlineTextSelectionScrollGuard.ScrollOffsetSnapshot] = []

    override init(frame: CGRect, textContainer: NSTextContainer?) {
        super.init(frame: frame, textContainer: textContainer)
        hardenSelectionGestures()
        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: InlineSelectableUITextView, _) in
            self.applyDynamicLinkAttributes()
            self.setNeedsDisplay()
        }
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func applyDynamicLinkAttributes() {
        linkTextAttributes = [.foregroundColor: linkColorProvider]
    }

    var hasActiveGesture: Bool {
        gestureRecognizers?.contains { $0.state == .began || $0.state == .changed } ?? false
    }

    func hardenSelectionGestures() {
        for interaction in interactions {
            guard let textInteraction = interaction as? UITextInteraction else { continue }
            if type(of: textInteraction) == UITextInteraction.self, textInteraction.delegate == nil {
                textInteraction.delegate = self
            }
        }
        InlineTextSelectionScrollGuard.disableAccidentalScrollSelectionGestures(in: self)
        if textDragInteraction?.isEnabled == true {
            textDragInteraction?.isEnabled = false
        }
    }

    func clearSelectionSynchronously() {
        let hasNonEmptyRange = selectedRange.length > 0
            || (selectedTextRange.map { !$0.isEmpty } ?? false)
        guard hasNonEmptyRange else { return }
        selectedTextRange = nil
        if selectedRange.length > 0 {
            selectedRange = NSRange(location: 0, length: 0)
        }
    }

    func resetTouchScrollTracking() {
        lastTouchEventTimestamp = -1
        touchStartedDuringScroll = false
        touchStartScrollOffsets.removeAll(keepingCapacity: true)
    }

    func prepareForPoolReuse() {
        if isFirstResponder {
            _ = resignFirstResponder()
        }
        clearSelectionSynchronously()
        resetTouchScrollTracking()
        for gesture in gestureRecognizers ?? [] where gesture.state == .began || gesture.state == .changed {
            gesture.isEnabled = false
            gesture.isEnabled = true
        }
        hardenSelectionGestures()
    }

    override func addInteraction(_ interaction: any UIInteraction) {
        super.addInteraction(interaction)
        hardenSelectionGestures()
    }

    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
        let hit = super.hitTest(point, with: event)
        if hit != nil, let event, event.type == .touches {
            let ancestors = InlineTextSelectionScrollGuard.enclosingScrollViews(of: self)
            let movingNow = ancestors.contains(where: InlineTextSelectionScrollGuard.isScrollViewActivelyMoving)
            if event.timestamp != lastTouchEventTimestamp {
                lastTouchEventTimestamp = event.timestamp
                touchStartedDuringScroll = movingNow
                touchStartScrollOffsets = InlineTextSelectionScrollGuard.snapshotOffsets(of: ancestors)
            } else if movingNow {
                touchStartedDuringScroll = true
            }
        }
        return hit
    }

    func interactionShouldBegin(_ interaction: UITextInteraction, at point: CGPoint) -> Bool {
        let gestures = interaction.gesturesForFailureRequirements
        if !gestures.isEmpty && gestures.allSatisfy(InlineTextSelectionScrollGuard.isAccidentalScrollSelectionGesture) {
            return false
        }
        if !gestures.isEmpty && gestures.allSatisfy({ $0 is UITapGestureRecognizer }) {
            // Non-editable tap interaction (SingleTap): only allow when clearing an active selection
            // or resigning first responder so plain taps never build repeated-tap selection history.
            // Link taps route via `_UITextMenuLinkInteraction` and bypass this delegate.
            return selectedRange.length > 0 || isFirstResponder
        }
        if gestures.contains(where: { $0 is UILongPressGestureRecognizer }) {
            if touchStartedDuringScroll
                || InlineTextSelectionScrollGuard.isAnyEnclosingScrollViewMoving(of: self)
                || InlineTextSelectionScrollGuard.hasAnySnapshotMoved(touchStartScrollOffsets) {
                return false
            }
            return true
        }
        return !InlineTextSelectionScrollGuard.isAnyEnclosingScrollViewMoving(of: self)
    }

    override func canPerformAction(_ action: Selector, withSender sender: Any?) -> Bool {
        if action == #selector(selectAll(_:)) {
            let total = attributedText?.length ?? 0
            return total > 0 && selectedRange.length < total
        }
        return super.canPerformAction(action, withSender: sender)
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window != nil {
            applyDynamicLinkAttributes()
            hardenSelectionGestures()
            onMoveToWindow?()
        } else {
            resetTouchScrollTracking()
            clearSelectionSynchronously()
            if isFirstResponder {
                _ = resignFirstResponder()
            }
        }
    }

    override func becomeFirstResponder() -> Bool {
        let didBecome = super.becomeFirstResponder()
        if didBecome {
            InlineSelectableTextViewPool.shared.registerFirstResponder(self)
        }
        hardenSelectionGestures()
        return didBecome
    }

    override func resignFirstResponder() -> Bool {
        let didResign = super.resignFirstResponder()
        if didResign {
            InlineSelectableTextViewPool.shared.unregisterFirstResponder(self)
        }
        hardenSelectionGestures()
        if didResign {
            clearSelectionSynchronously()
            let callback = onDidResignFirstResponder
            DispatchQueue.main.async { [weak self] in
                guard let self, !self.isFirstResponder else { return }
                self.clearSelectionSynchronously()
                callback?()
            }
        }
        return didResign
    }
}

private struct InlineSelectableTextView: UIViewRepresentable {
    let cacheKey: String
    let attributedText: NSAttributedString
    let isUserBubble: Bool
    var wrapsLines: Bool = true
    var shrinkToFitWidth: Bool = false
    var copyWholeActionTitle: String = L("复制全文", "Copy All")
    var copyWholeTextOverride: String? = nil
    var initialSelectAll: Bool = false
    var autoFocusOnAppear: Bool = false
    var autoResignWhenSelectionClears: Bool = true
    var onDidResignFirstResponder: (() -> Void)? = nil

    @Environment(\.openURL) private var openURL
    @Environment(\.leverMarkdownMenuContext) private var menuContext
    @Environment(\.leverMarkdownMedia) private var media
    @Environment(\.leverOpenFileInWorkspace) private var openFileInWorkspace

    func makeCoordinator() -> Coordinator {
        Coordinator()
    }

    func makeUIView(context: Context) -> InlineSelectableUITextView {
        let textView = InlineSelectableTextViewPool.shared.dequeue()
        configureWrapping(on: textView)
        if textView.lastThemeIsUserBubble != isUserBubble {
            applyTheme(to: textView)
        }
        if textView.currentContentKey != cacheKey {
            textView.attributedText = attributedText
            textView.currentContentKey = cacheKey
        }
        textView.delegate = context.coordinator

        let coordinator = context.coordinator
        coordinator.lastCacheKey = cacheKey
        coordinator.lastIsUserBubble = isUserBubble
        coordinator.lastWrapsLines = wrapsLines
        syncCoordinator(coordinator)

        textView.onDidResignFirstResponder = { [weak coordinator] in
            coordinator?.hadNonEmptySelection = false
            coordinator?.onDidResignFirstResponder?()
        }
        textView.onMoveToWindow = { [weak textView, weak coordinator] in
            guard let textView, let coordinator else { return }
            coordinator.applyInitialSelectionIfNeeded(on: textView)
        }
        return textView
    }

    func updateUIView(_ textView: InlineSelectableUITextView, context: Context) {
        let coordinator = context.coordinator
        syncCoordinator(coordinator)

        if coordinator.lastIsUserBubble != isUserBubble || textView.lastThemeIsUserBubble != isUserBubble {
            coordinator.lastIsUserBubble = isUserBubble
            applyTheme(to: textView)
        }

        if coordinator.lastWrapsLines != wrapsLines || textView.lastWrapsLines != wrapsLines {
            coordinator.lastWrapsLines = wrapsLines
            configureWrapping(on: textView)
            coordinator.invalidateMeasuredSize()
            textView.invalidateIntrinsicContentSize()
        }

        if coordinator.lastCacheKey != cacheKey || textView.currentContentKey != cacheKey {
            if textView.isFirstResponder {
                _ = textView.resignFirstResponder()
            }
            textView.clearSelectionSynchronously()
            textView.attributedText = attributedText
            textView.currentContentKey = cacheKey
            coordinator.lastCacheKey = cacheKey
            coordinator.hadNonEmptySelection = false
            coordinator.invalidateMeasuredSize()
            textView.invalidateIntrinsicContentSize()
        }

        coordinator.applyInitialSelectionIfNeeded(on: textView)
    }

    static func dismantleUIView(_ uiView: InlineSelectableUITextView, coordinator: Coordinator) {
        InlineSelectableTextViewPool.shared.recycle(uiView)
    }

    func sizeThatFits(
        _ proposal: ProposedViewSize,
        uiView: InlineSelectableUITextView,
        context: Context
    ) -> CGSize? {
        let coordinator = context.coordinator

        if !wrapsLines {
            if coordinator.measuredKey == cacheKey, let cached = coordinator.unwrappedSize {
                return cached
            }
            let globalKey = "\(cacheKey)|u"
            if let hit = InlineTextSizeCache.shared.size(for: globalKey) {
                coordinator.measuredKey = cacheKey
                coordinator.unwrappedSize = hit
                return hit
            }
            configureWrapping(on: uiView)
            let fit = uiView.sizeThatFits(
                CGSize(width: CGFloat.greatestFiniteMagnitude, height: CGFloat.greatestFiniteMagnitude)
            )
            let size = CGSize(width: ceil(fit.width + 1), height: ceil(fit.height))
            InlineTextSizeCache.shared.record(size, for: globalKey)
            coordinator.measuredKey = cacheKey
            coordinator.unwrappedSize = size
            return size
        }

        guard let proposedWidth = proposal.width, proposedWidth.isFinite else {
            if coordinator.measuredKey == cacheKey, let cached = coordinator.unwrappedSize {
                return cached
            }
            let globalKey = "\(cacheKey)|i"
            if let hit = InlineTextSizeCache.shared.size(for: globalKey) {
                coordinator.measuredKey = cacheKey
                coordinator.unwrappedSize = hit
                return hit
            }
            let fit = uiView.sizeThatFits(
                CGSize(width: CGFloat.greatestFiniteMagnitude, height: CGFloat.greatestFiniteMagnitude)
            )
            let size = CGSize(width: ceil(fit.width + 0.5), height: ceil(fit.height))
            InlineTextSizeCache.shared.record(size, for: globalKey)
            coordinator.measuredKey = cacheKey
            coordinator.unwrappedSize = size
            return size
        }

        if proposedWidth <= 0 {
            return .zero
        }

        let bucket = Int((proposedWidth * 2).rounded())
        if coordinator.measuredKey == cacheKey,
           coordinator.lastWidthBucket == bucket,
           coordinator.lastShrinkToFit == shrinkToFitWidth,
           let cached = coordinator.lastWrappedSize {
            return cached
        }

        let globalKey = "\(cacheKey)|w\(bucket)|\(shrinkToFitWidth ? 1 : 0)"
        if let hit = InlineTextSizeCache.shared.size(for: globalKey) {
            coordinator.measuredKey = cacheKey
            coordinator.lastWidthBucket = bucket
            coordinator.lastShrinkToFit = shrinkToFitWidth
            coordinator.lastWrappedSize = hit
            return hit
        }

        configureWrapping(on: uiView)
        let fit = uiView.sizeThatFits(
            CGSize(width: proposedWidth, height: CGFloat.greatestFiniteMagnitude)
        )
        let width: CGFloat = shrinkToFitWidth
            ? min(proposedWidth, ceil(fit.width + 0.5))
            : proposedWidth
        let height = ceil(fit.height)
        let size = CGSize(width: width, height: height)

        InlineTextSizeCache.shared.record(size, for: globalKey)
        coordinator.measuredKey = cacheKey
        coordinator.lastWidthBucket = bucket
        coordinator.lastShrinkToFit = shrinkToFitWidth
        coordinator.lastWrappedSize = size
        return size
    }

    private func configureWrapping(on textView: InlineSelectableUITextView) {
        guard textView.lastWrapsLines != wrapsLines else { return }
        textView.lastWrapsLines = wrapsLines
        textView.textContainer.widthTracksTextView = wrapsLines
        if wrapsLines {
            textView.textContainer.size = CGSize(
                width: textView.bounds.width > 0 ? textView.bounds.width : 0,
                height: CGFloat.greatestFiniteMagnitude
            )
        } else {
            textView.textContainer.size = CGSize(
                width: CGFloat.greatestFiniteMagnitude,
                height: CGFloat.greatestFiniteMagnitude
            )
        }
        textView.layoutManager.textContainerChangedGeometry(textView.textContainer)
        textView.invalidateIntrinsicContentSize()
        textView.setNeedsLayout()
        textView.setNeedsDisplay()
    }

    private func applyTheme(to textView: InlineSelectableUITextView) {
        let linkColor = UIColor(isUserBubble ? LeverTheme.userBubbleLink : LeverTheme.syncBlue)
        textView.lastThemeIsUserBubble = isUserBubble
        textView.linkColorProvider = linkColor
        textView.tintColor = linkColor
        textView.applyDynamicLinkAttributes()
    }

    private func syncCoordinator(_ coordinator: Coordinator) {
        coordinator.onOpenURL = { [openURL] url in
            openURL(url)
        }
        coordinator.menuContext = menuContext
        coordinator.canAccessWorkspace = media.canAccessWorkspace
        coordinator.onOpenFileInWorkspace = openFileInWorkspace.map { action in
            { url in action(url) }
        }
        coordinator.copyWholeActionTitle = copyWholeActionTitle
        coordinator.copyWholeTextOverride = copyWholeTextOverride
        coordinator.initialSelectAll = initialSelectAll
        coordinator.autoFocusOnAppear = autoFocusOnAppear
        coordinator.autoResignWhenSelectionClears = autoResignWhenSelectionClears
        coordinator.onDidResignFirstResponder = onDidResignFirstResponder
    }

    final class Coordinator: NSObject, UITextViewDelegate {
        var onOpenURL: ((URL) -> Void)?
        var menuContext: MarkdownTextMenuContext?
        var canAccessWorkspace = false
        var onOpenFileInWorkspace: ((URL) -> Void)?
        var copyWholeActionTitle = L("复制全文", "Copy All")
        var copyWholeTextOverride: String?
        var initialSelectAll = false
        var autoFocusOnAppear = false
        var autoResignWhenSelectionClears = true
        var onDidResignFirstResponder: (() -> Void)?

        var lastCacheKey = ""
        var lastIsUserBubble = false
        var lastWrapsLines = true
        var hadNonEmptySelection = false
        var didApplyInitialSelection = false

        var measuredKey = ""
        var lastWidthBucket: Int?
        var lastShrinkToFit = false
        var lastWrappedSize: CGSize?
        var unwrappedSize: CGSize?

        func invalidateMeasuredSize() {
            measuredKey = ""
            lastWidthBucket = nil
            lastWrappedSize = nil
            unwrappedSize = nil
        }

        func applyInitialSelectionIfNeeded(on textView: InlineSelectableUITextView) {
            guard !didApplyInitialSelection, textView.window != nil else { return }
            guard initialSelectAll || autoFocusOnAppear else { return }
            didApplyInitialSelection = true
            let shouldSelectAll = initialSelectAll
            DispatchQueue.main.async { [weak textView, weak self] in
                guard let textView, textView.window != nil, textView.attributedText.length > 0 else { return }
                textView.becomeFirstResponder()
                if shouldSelectAll {
                    textView.selectAll(nil)
                    self?.hadNonEmptySelection = textView.selectedRange.length > 0
                }
            }
        }

        func textViewDidChangeSelection(_ textView: UITextView) {
            let length = textView.selectedRange.length
            if length > 0 {
                hadNonEmptySelection = true
                return
            }
            guard autoResignWhenSelectionClears else { return }
            guard hadNonEmptySelection || (!autoFocusOnAppear && textView.isFirstResponder) else { return }
            hadNonEmptySelection = false
            if let inline = textView as? InlineSelectableUITextView {
                scheduleResignIfEmpty(on: inline, attemptsRemaining: 5)
            }
        }

        private func scheduleResignIfEmpty(on inline: InlineSelectableUITextView, attemptsRemaining: Int) {
            let delay: TimeInterval = attemptsRemaining == 5 ? 0 : 0.08
            let work: @MainActor () -> Void = { [weak self, weak inline] in
                guard let self, let inline,
                      self.autoResignWhenSelectionClears,
                      inline.isFirstResponder,
                      inline.selectedRange.length == 0 else {
                    return
                }
                if inline.hasActiveGesture {
                    if attemptsRemaining > 1 {
                        self.scheduleResignIfEmpty(on: inline, attemptsRemaining: attemptsRemaining - 1)
                    }
                    return
                }
                _ = inline.resignFirstResponder()
            }
            if delay == 0 {
                DispatchQueue.main.async(execute: work)
            } else {
                DispatchQueue.main.asyncAfter(deadline: .now() + delay, execute: work)
            }
        }

        func textView(
            _ textView: UITextView,
            primaryActionFor textItem: UITextItem,
            defaultAction: UIAction
        ) -> UIAction? {
            if case .link(let url) = textItem.content {
                return UIAction { [weak self] _ in
                    self?.onOpenURL?(url)
                }
            }
            return defaultAction
        }

        func textView(
            _ textView: UITextView,
            menuConfigurationFor textItem: UITextItem,
            defaultMenu: UIMenu
        ) -> UITextItem.MenuConfiguration? {
            guard case .link(let url) = textItem.content else {
                return UITextItem.MenuConfiguration(menu: defaultMenu)
            }
            switch ChatLinkResolver.classify(url) {
            case .web, .system:
                // Preserves iOS's native live webpage preview card and system link context menu.
                return UITextItem.MenuConfiguration(menu: defaultMenu)

            case .file(let target):
                let copyPath: String = {
                    if let line = target.line {
                        if let col = target.column {
                            return "\(target.rawDisplayPath):\(line):\(col)"
                        }
                        return "\(target.rawDisplayPath):\(line)"
                    }
                    return target.rawDisplayPath
                }()
                var actions: [UIAction] = []
                let isPreviewableHTML = canAccessWorkspace
                    && target.isHTML
                    && target.line == nil
                    && !target.isExplicitDirectory
                if isPreviewableHTML, let openInWorkspace = onOpenFileInWorkspace {
                    actions.append(
                        UIAction(
                            title: L("快速预览", "Quick Preview"),
                            image: UIImage(systemName: "arrow.up.left.and.arrow.down.right")
                        ) { [weak self] _ in
                            self?.onOpenURL?(url)
                        }
                    )
                    actions.append(
                        UIAction(
                            title: L("在文件中打开", "Open in Files"),
                            image: UIImage(systemName: "doc.text")
                        ) { _ in
                            openInWorkspace(url)
                        }
                    )
                } else {
                    let title = target.isExplicitDirectory ? L("打开目录", "Open Folder") : L("打开文件", "Open File")
                    let icon = target.isExplicitDirectory ? "folder" : "doc.text"
                    actions.append(
                        UIAction(title: title, image: UIImage(systemName: icon)) { [weak self] _ in
                            self?.onOpenURL?(url)
                        }
                    )
                }
                actions.append(
                    UIAction(title: L("复制路径", "Copy Path"), image: UIImage(systemName: "doc.on.doc")) { _ in
                        UIPasteboard.general.string = copyPath
                        Haptics.light()
                    }
                )
                let menu = UIMenu(title: copyPath, children: actions)
                return UITextItem.MenuConfiguration(preview: nil, menu: menu)

            case .anchor, .unsupported:
                return UITextItem.MenuConfiguration(preview: nil, menu: defaultMenu)
            }
        }

        func textView(
            _ textView: UITextView,
            editMenuForTextIn range: NSRange,
            suggestedActions: [UIMenuElement]
        ) -> UIMenu? {
            guard range.length > 0 else { return nil }
            let fullNSString = (textView.attributedText?.string ?? "") as NSString
            let validRange = range.location != NSNotFound
                && range.location + range.length <= fullNSString.length
            let selected = validRange ? fullNSString.substring(with: range) : ""

            var extras: [UIAction] = []
            if let overrideText = copyWholeTextOverride, !overrideText.isEmpty, selected != overrideText {
                let title = copyWholeActionTitle
                extras.append(
                    UIAction(title: title, image: UIImage(systemName: "doc.on.doc")) { _ in
                        UIPasteboard.general.string = overrideText
                        Haptics.light()
                    }
                )
            }

            if let ctx = menuContext {
                let messageText = ctx.messageText
                if let fullTurn = ctx.resolveFullTurnText(), fullTurn != messageText {
                    if copyWholeTextOverride == nil && !messageText.isEmpty && selected != messageText {
                        extras.append(
                            UIAction(title: L("复制本段", "Copy Block"), image: UIImage(systemName: "doc.on.doc")) { _ in
                                UIPasteboard.general.string = messageText
                                Haptics.light()
                            }
                        )
                    }
                    extras.append(
                        UIAction(title: L("复制整轮", "Copy Full Reply"), image: UIImage(systemName: "doc.on.doc.fill")) { _ in
                            UIPasteboard.general.string = fullTurn
                            Haptics.light()
                        }
                    )
                } else if copyWholeTextOverride == nil, !messageText.isEmpty, selected != messageText {
                    let title = copyWholeActionTitle
                    extras.append(
                        UIAction(title: title, image: UIImage(systemName: "doc.on.doc")) { _ in
                            UIPasteboard.general.string = messageText
                            Haptics.light()
                        }
                    )
                }
            }

            guard !extras.isEmpty else { return nil }
            return UIMenu(children: suggestedActions + extras)
        }
    }
}

// MARK: - Inline Selectable Markdown View Tree

private struct InlineSelectableMarkdownBlocksView: View, Equatable {
    let contentKey: String
    let blocks: [InlineMarkdownBlock]
    let isUserBubble: Bool
    let foreground: Color
    var compactSpacing: Bool = false
    let theme: StructuredText.HighlighterTheme
    let media: MarkdownMediaLoader
    let emptyEmojiLoader: MarkdownMediaLoader

    static func == (lhs: InlineSelectableMarkdownBlocksView, rhs: InlineSelectableMarkdownBlocksView) -> Bool {
        lhs.contentKey == rhs.contentKey
            && lhs.isUserBubble == rhs.isUserBubble
            && lhs.compactSpacing == rhs.compactSpacing
            && lhs.foreground == rhs.foreground
            && lhs.media == rhs.media
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(blocks.indices, id: \.self) { idx in
                blockView(blocks[idx], index: idx)
            }
        }
    }

    @ViewBuilder
    private func blockView(_ block: InlineMarkdownBlock, index: Int) -> some View {
        switch block {
        case let .attributed(key, text, topSpacing, bottomSpacing):
            InlineSelectableTextView(
                cacheKey: key,
                attributedText: text.value,
                isUserBubble: isUserBubble,
                wrapsLines: true,
                shrinkToFitWidth: isUserBubble
            )
            .padding(.top, topSpacing)
            .padding(.bottom, bottomSpacing)

        case let .codeBlock(key, language, code, attributedCode, topSpacing, bottomSpacing):
            DirectCodeBlockCard(
                language: language,
                code: code,
                isUserBubble: isUserBubble,
                allowInlineSelection: true,
                prebuiltCodeKey: key,
                prebuiltAttributedCode: attributedCode
            )
            .equatable()
            .padding(.top, topSpacing)
            .padding(.bottom, bottomSpacing)

        case let .table(table, topSpacing, bottomSpacing):
            InlineSelectableTableBlockView(
                table: table,
                isUserBubble: isUserBubble,
                foreground: foreground
            )
            .padding(.top, topSpacing)
            .padding(.bottom, bottomSpacing)

        case let .blockQuote(children, topSpacing, bottomSpacing):
            let quoteFg = isUserBubble ? LeverTheme.userBubbleInk.opacity(0.86) : LeverTheme.inkSecondary
            HStack(alignment: .top, spacing: 10) {
                RoundedRectangle(cornerRadius: 1.5, style: .continuous)
                    .fill(isUserBubble ? LeverTheme.userBubbleInk.opacity(0.45) : LeverTheme.hairlineStrong)
                    .frame(width: 3)
                InlineSelectableMarkdownBlocksView(
                    contentKey: "\(contentKey)#q\(index)",
                    blocks: children,
                    isUserBubble: isUserBubble,
                    foreground: quoteFg,
                    compactSpacing: true,
                    theme: theme,
                    media: media,
                    emptyEmojiLoader: emptyEmojiLoader
                )
                .equatable()
            }
            .fixedSize(horizontal: false, vertical: true)
            .padding(.top, topSpacing)
            .padding(.bottom, bottomSpacing)

        case let .unorderedList(depth, items, bottomSpacing):
            let bullet = MarkdownListBullets.symbol(forDepth: depth)
            VStack(alignment: .leading, spacing: 5) {
                ForEach(items.indices, id: \.self) { itemIdx in
                    HStack(alignment: .top, spacing: 7) {
                        Text(bullet)
                            .font(.system(size: 15))
                            .lineSpacing(15 * 0.28)
                            .foregroundStyle(foreground)
                            .frame(minWidth: 12, alignment: .center)
                        InlineSelectableMarkdownBlocksView(
                            contentKey: "\(contentKey)#u\(index).\(itemIdx)",
                            blocks: items[itemIdx],
                            isUserBubble: isUserBubble,
                            foreground: foreground,
                            compactSpacing: true,
                            theme: theme,
                            media: media,
                            emptyEmojiLoader: emptyEmojiLoader
                        )
                        .equatable()
                    }
                }
            }
            .padding(.bottom, bottomSpacing)

        case let .orderedList(items, bottomSpacing):
            let maxDigits = max(1, String(items.map(\.ordinal).max() ?? 1).count)
            let markerWidth = max(18, CGFloat(maxDigits) * 8.8 + 6)
            VStack(alignment: .leading, spacing: 5) {
                ForEach(items.indices, id: \.self) { itemIdx in
                    let item = items[itemIdx]
                    HStack(alignment: .top, spacing: 7) {
                        Text("\(item.ordinal).")
                            .font(.system(size: 15).monospacedDigit())
                            .lineSpacing(15 * 0.28)
                            .foregroundStyle(foreground)
                            .frame(width: markerWidth, alignment: .trailing)
                        InlineSelectableMarkdownBlocksView(
                            contentKey: "\(contentKey)#o\(index).\(itemIdx)",
                            blocks: item.blocks,
                            isUserBubble: isUserBubble,
                            foreground: foreground,
                            compactSpacing: true,
                            theme: theme,
                            media: media,
                            emptyEmojiLoader: emptyEmojiLoader
                        )
                        .equatable()
                    }
                }
            }
            .padding(.bottom, bottomSpacing)

        case let .thematicBreak(verticalPadding):
            Rectangle()
                .fill(isUserBubble ? LeverTheme.userBubbleTableDivider : LeverTheme.hairline)
                .frame(height: 1)
                .padding(.vertical, verticalPadding)

        case let .structuredFallback(key, prepared, plainFallback, topSpacing, bottomSpacing):
            InlineSelectableFallbackBlockView(
                cacheKey: key,
                prepared: prepared,
                plainFallback: plainFallback,
                isUserBubble: isUserBubble,
                foreground: foreground,
                theme: theme,
                media: media,
                emptyEmojiLoader: emptyEmojiLoader
            )
            .padding(.top, topSpacing)
            .padding(.bottom, bottomSpacing)
        }
    }
}

// MARK: - Synchronous Frame-0 Native GFM Table Renderer

/// Custom attribute key used on native table canvas cells so `NSLayoutManager` draws crisp
/// Lever-blue links without TextKit 1's automatic `.link` underline while still preserving
/// exact URL hit-testing on tap.
private let MarkdownTableLinkAttributeKey = NSAttributedString.Key("LeverMarkdownTableLinkURL")

private struct MarkdownTableMetrics {
    let containerWidth: CGFloat
    let contentWidth: CGFloat
    let totalHeight: CGFloat
    let colWidths: [CGFloat]
    let colOrigins: [CGFloat]
    let rowHeights: [CGFloat]
    let rowOrigins: [CGFloat]
    let cellTextSizes: [[CGSize]]
    let expandToContainer: Bool

    static let empty = MarkdownTableMetrics(
        containerWidth: 0,
        contentWidth: 0,
        totalHeight: 0,
        colWidths: [],
        colOrigins: [],
        rowHeights: [],
        rowOrigins: [],
        cellTextSizes: [],
        expandToContainer: false
    )
}

@MainActor
private final class MarkdownTableMetricsCache {
    static let shared = MarkdownTableMetricsCache()
    private let cache = BoundedLRUCache<MarkdownTableMetrics>(countLimit: 400, totalCostLimit: 256 * 1024)

    private init() {}

    func metrics(for key: String) -> MarkdownTableMetrics? {
        cache.get(key)
    }

    func record(_ metrics: MarkdownTableMetrics, for key: String) {
        let cellCount = metrics.rowHeights.count * metrics.colWidths.count
        cache.set(key, value: metrics, cost: max(128, cellCount * 24))
    }

    func clear() {
        cache.removeAll()
    }
}

/// Computes, draws, and hit-tests GFM tables with a single shared TextKit 1 layout engine so
/// Frame-0 `sizeThatFits`, `UIView.draw(_:)`, and link tap hit-testing match to the sub-pixel.
@MainActor
private enum MarkdownTableMetricsEngine {
    static let borderInset: CGFloat = 0.5
    static let dividerWidth: CGFloat = 0.5
    static let cellPaddingH: CGFloat = 10
    static let cellPaddingV: CGFloat = 8
    static let minColumnWidth: CGFloat = 44
    static let fallbackContainerWidth: CGFloat = 326
    private static let minRowHeight: CGFloat = ceil(UIFont.systemFont(ofSize: 12.5).lineHeight) + cellPaddingV * 2

    private static let scratchStorage = NSTextStorage()
    private static let scratchLayoutManager: NSLayoutManager = {
        let lm = NSLayoutManager()
        let container = NSTextContainer(size: CGSize(width: 0, height: CGFloat.greatestFiniteMagnitude))
        container.lineFragmentPadding = 0
        container.lineBreakMode = .byWordWrapping
        lm.addTextContainer(container)
        scratchStorage.addLayoutManager(lm)
        return lm
    }()
    private static var scratchContainer: NSTextContainer {
        scratchLayoutManager.textContainers[0]
    }

    static func metrics(
        for table: MarkdownTableData,
        containerWidth: CGFloat,
        expandToContainer: Bool
    ) -> MarkdownTableMetrics {
        let colCount = table.columnCount
        let rowCount = table.rows.count
        guard colCount > 0, rowCount > 0 else { return .empty }

        let effectiveContainer = containerWidth > 1 ? containerWidth : fallbackContainerWidth
        let widthBucket = Int((effectiveContainer * 2).rounded())
        let cacheKey = "\(table.key)|\(expandToContainer ? 1 : 0)|w\(widthBucket)"
        if let hit = MarkdownTableMetricsCache.shared.metrics(for: cacheKey) {
            return hit
        }

        let innerAvailable = max(minColumnWidth, effectiveContainer - borderInset * 2)
        let baseMaxCol = min(max(effectiveContainer * 0.65, 210), 280)
        let maxColWidth = colCount == 1 ? max(baseMaxCol, innerAvailable) : baseMaxCol

        var idealWidths = Array(repeating: minColumnWidth, count: colCount)
        for row in table.rows {
            let limit = min(colCount, row.cells.count)
            for col in 0..<limit {
                let attr = row.cells[col].value
                guard attr.length > 0 else { continue }
                let textW = measureUnboundedWidth(attr)
                idealWidths[col] = max(idealWidths[col], textW + cellPaddingH * 2)
            }
        }

        var colWidths = idealWidths.map { min(max($0, minColumnWidth), maxColWidth) }
        let dividersH = CGFloat(max(0, colCount - 1)) * dividerWidth
        let targetInnerWidth = max(0, effectiveContainer - borderInset * 2 - dividersH)

        if expandToContainer {
            let currentSum = colWidths.reduce(0, +)
            var extra = targetInnerWidth - currentSum
            if extra > 0.5 {
                // First give extra space to columns clamped below their natural width so fewer lines wrap.
                let unmetNeeds = (0..<colCount).map { max(0, idealWidths[$0] - colWidths[$0]) }
                let totalUnmet = unmetNeeds.reduce(0, +)
                if totalUnmet > 0.5 {
                    let grant = min(extra, totalUnmet)
                    for col in 0..<colCount where unmetNeeds[col] > 0 {
                        colWidths[col] += grant * (unmetNeeds[col] / totalUnmet)
                    }
                    extra -= grant
                }
                if extra > 0.5 {
                    let updatedSum = colWidths.reduce(0, +)
                    if updatedSum > 0 {
                        for col in 0..<colCount {
                            colWidths[col] += extra * (colWidths[col] / updatedSum)
                        }
                    }
                }
            }
        }

        for col in 0..<colCount {
            colWidths[col] = floor(colWidths[col] * 2) / 2
        }
        if expandToContainer {
            let roundedSum = colWidths.reduce(0, +)
            let remainder = targetInnerWidth - roundedSum
            if abs(remainder) > 0.01 && remainder > 0 {
                colWidths[colCount - 1] += remainder
            }
        }

        var colOrigins: [CGFloat] = []
        colOrigins.reserveCapacity(colCount)
        var cursorX = borderInset
        for col in 0..<colCount {
            colOrigins.append(cursorX)
            cursorX += colWidths[col] + (col + 1 < colCount ? dividerWidth : 0)
        }
        let contentWidth = max(
            expandToContainer ? effectiveContainer : 0,
            ceil((cursorX + borderInset) * 2) / 2
        )

        var rowHeights: [CGFloat] = []
        rowHeights.reserveCapacity(rowCount)
        var cellTextSizes: [[CGSize]] = []
        cellTextSizes.reserveCapacity(rowCount)

        for row in table.rows {
            var rowH = minRowHeight
            var sizes = Array(repeating: CGSize.zero, count: colCount)
            let limit = min(colCount, row.cells.count)
            for col in 0..<limit {
                let attr = row.cells[col].value
                guard attr.length > 0 else { continue }
                let availableTextW = max(1, colWidths[col] - cellPaddingH * 2)
                let size = measureWrappedSize(attr, maxWidth: availableTextW)
                sizes[col] = size
                rowH = max(rowH, size.height + cellPaddingV * 2)
            }
            rowHeights.append(ceil(rowH))
            cellTextSizes.append(sizes)
        }

        var rowOrigins: [CGFloat] = []
        rowOrigins.reserveCapacity(rowCount)
        var cursorY = borderInset
        for row in 0..<rowCount {
            rowOrigins.append(cursorY)
            cursorY += rowHeights[row] + (row + 1 < rowCount ? dividerWidth : 0)
        }
        let totalHeight = ceil(cursorY + borderInset)

        let result = MarkdownTableMetrics(
            containerWidth: effectiveContainer,
            contentWidth: contentWidth,
            totalHeight: totalHeight,
            colWidths: colWidths,
            colOrigins: colOrigins,
            rowHeights: rowHeights,
            rowOrigins: rowOrigins,
            cellTextSizes: cellTextSizes,
            expandToContainer: expandToContainer
        )
        MarkdownTableMetricsCache.shared.record(result, for: cacheKey)
        return result
    }

    private static func measureUnboundedWidth(_ attr: NSAttributedString) -> CGFloat {
        guard attr.length > 0 else { return 0 }
        scratchStorage.setAttributedString(attr)
        scratchContainer.size = CGSize(width: CGFloat(100_000), height: CGFloat.greatestFiniteMagnitude)
        scratchLayoutManager.ensureLayout(for: scratchContainer)
        let glyphCount = scratchLayoutManager.numberOfGlyphs
        guard glyphCount > 0 else { return 0 }
        var maxWidth: CGFloat = 0
        var glyphIndex = 0
        while glyphIndex < glyphCount {
            var lineRange = NSRange()
            let lineUsed = scratchLayoutManager.lineFragmentUsedRect(forGlyphAt: glyphIndex, effectiveRange: &lineRange)
            maxWidth = max(maxWidth, lineUsed.width)
            let next = NSMaxRange(lineRange)
            guard next > glyphIndex else { break }
            glyphIndex = next
        }
        return ceil(maxWidth + 0.5)
    }

    private static func measureWrappedSize(_ attr: NSAttributedString, maxWidth: CGFloat) -> CGSize {
        guard attr.length > 0 else { return .zero }
        scratchStorage.setAttributedString(attr)
        scratchContainer.size = CGSize(width: max(1, maxWidth), height: .greatestFiniteMagnitude)
        scratchLayoutManager.ensureLayout(for: scratchContainer)
        let used = scratchLayoutManager.usedRect(for: scratchContainer)
        return CGSize(width: min(maxWidth, ceil(used.width + 0.5)), height: ceil(used.height))
    }

    static func drawText(_ attr: NSAttributedString, in textRect: CGRect, textSize: CGSize) {
        guard attr.length > 0, textRect.width > 0.5, textRect.height > 0.5 else { return }
        scratchStorage.setAttributedString(attr)
        scratchContainer.size = CGSize(width: textRect.width, height: .greatestFiniteMagnitude)
        scratchLayoutManager.ensureLayout(for: scratchContainer)
        let glyphRange = scratchLayoutManager.glyphRange(for: scratchContainer)
        guard glyphRange.length > 0 else { return }
        let drawY = textRect.minY + max(0, floor((textRect.height - textSize.height) * 0.5))
        let origin = CGPoint(x: textRect.minX, y: drawY)
        scratchLayoutManager.drawBackground(forGlyphRange: glyphRange, at: origin)
        scratchLayoutManager.drawGlyphs(forGlyphRange: glyphRange, at: origin)
    }

    static func linkURL(
        in attr: NSAttributedString,
        at point: CGPoint,
        textRect: CGRect,
        textSize: CGSize
    ) -> URL? {
        guard attr.length > 0, textRect.width > 0.5, textRect.height > 0.5 else { return nil }
        let drawY = textRect.minY + max(0, floor((textRect.height - textSize.height) * 0.5))
        let localPoint = CGPoint(x: point.x - textRect.minX, y: point.y - drawY)
        guard localPoint.x >= -2, localPoint.x <= textRect.width + 2,
              localPoint.y >= -2, localPoint.y <= textSize.height + 2 else {
            return nil
        }

        scratchStorage.setAttributedString(attr)
        scratchContainer.size = CGSize(width: textRect.width, height: .greatestFiniteMagnitude)
        scratchLayoutManager.ensureLayout(for: scratchContainer)
        let glyphCount = scratchLayoutManager.numberOfGlyphs
        guard glyphCount > 0 else { return nil }

        var fraction: CGFloat = 0
        let glyphIndex = scratchLayoutManager.glyphIndex(
            for: localPoint,
            in: scratchContainer,
            fractionOfDistanceThroughGlyph: &fraction
        )
        guard glyphIndex < glyphCount else { return nil }
        let glyphRect = scratchLayoutManager.boundingRect(
            forGlyphRange: NSRange(location: glyphIndex, length: 1),
            in: scratchContainer
        )
        guard glyphRect.insetBy(dx: -4, dy: -4).contains(localPoint) else { return nil }
        let charIndex = scratchLayoutManager.characterIndexForGlyph(at: glyphIndex)
        guard charIndex < attr.length else { return nil }
        return (attr.attribute(MarkdownTableLinkAttributeKey, at: charIndex, effectiveRange: nil) as? URL)
            ?? (attr.attribute(.link, at: charIndex, effectiveRange: nil) as? URL)
    }
}

@MainActor
private final class NativeMarkdownTableCanvasView: UIView {
    private var table: MarkdownTableData?
    private var metrics: MarkdownTableMetrics = .empty
    private var isUserBubble = false
    var onOpenURL: ((URL) -> Void)?

    private static let assistantBgColor = UIColor(LeverTheme.surface)
    private static let assistantHeaderBgColor = UIColor(LeverTheme.surfaceInset)
    private static let assistantDividerColor = UIColor(LeverTheme.hairline)
    private static let userBgColor = UIColor(LeverTheme.userBubbleTableBg)
    private static let userHeaderBgColor = UIColor(LeverTheme.userBubbleTableHeader)
    private static let userDividerColor = UIColor(LeverTheme.userBubbleTableDivider)

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isOpaque = false
        contentMode = .redraw

        let tap = UITapGestureRecognizer(target: self, action: #selector(handleTap(_:)))
        tap.cancelsTouchesInView = false
        tap.delaysTouchesBegan = false
        addGestureRecognizer(tap)

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: NativeMarkdownTableCanvasView, _) in
            self.setNeedsDisplay()
        }
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func update(table: MarkdownTableData, metrics: MarkdownTableMetrics, isUserBubble: Bool) {
        self.table = table
        self.metrics = metrics
        self.isUserBubble = isUserBubble
        setNeedsDisplay()
    }

    override func draw(_ rect: CGRect) {
        guard let table, let ctx = UIGraphicsGetCurrentContext() else { return }
        let rowCount = min(table.rows.count, metrics.rowOrigins.count)
        let colCount = min(table.columnCount, metrics.colOrigins.count)
        guard rowCount > 0, colCount > 0 else { return }

        let bgColor = (isUserBubble ? Self.userBgColor : Self.assistantBgColor)
            .resolvedColor(with: traitCollection)
        let headerBgColor = (isUserBubble ? Self.userHeaderBgColor : Self.assistantHeaderBgColor)
            .resolvedColor(with: traitCollection)
        let dividerColor = (isUserBubble ? Self.userDividerColor : Self.assistantDividerColor)
            .resolvedColor(with: traitCollection)

        ctx.setFillColor(bgColor.cgColor)
        ctx.fill(rect)

        for row in 0..<rowCount where table.rows[row].isHeader {
            let rowTop = row == 0 ? 0 : metrics.rowOrigins[row]
            let rowBottom = metrics.rowOrigins[row] + metrics.rowHeights[row]
            let headerRect = CGRect(x: 0, y: rowTop, width: bounds.width, height: rowBottom - rowTop)
            if headerRect.intersects(rect) {
                ctx.setFillColor(headerBgColor.cgColor)
                ctx.fill(headerRect)
            }
        }

        ctx.setFillColor(dividerColor.cgColor)
        let divW = MarkdownTableMetricsEngine.dividerWidth
        for row in 0..<(rowCount - 1) {
            let y = metrics.rowOrigins[row] + metrics.rowHeights[row]
            let line = CGRect(x: 0, y: y, width: bounds.width, height: divW)
            if line.intersects(rect) {
                ctx.fill(line)
            }
        }
        for col in 0..<(colCount - 1) {
            let x = metrics.colOrigins[col] + metrics.colWidths[col]
            let line = CGRect(x: x, y: 0, width: divW, height: bounds.height)
            if line.intersects(rect) {
                ctx.fill(line)
            }
        }

        let padH = MarkdownTableMetricsEngine.cellPaddingH
        let padV = MarkdownTableMetricsEngine.cellPaddingV
        for row in 0..<rowCount {
            let rowY = metrics.rowOrigins[row]
            let rowH = metrics.rowHeights[row]
            guard rowY + rowH >= rect.minY, rowY <= rect.maxY else { continue }
            let rowData = table.rows[row]
            let rowTextSizes = metrics.cellTextSizes[row]
            let limit = min(colCount, rowData.cells.count)
            for col in 0..<limit {
                let colX = metrics.colOrigins[col]
                let colW = metrics.colWidths[col]
                guard colX + colW >= rect.minX, colX <= rect.maxX else { continue }
                let attr = rowData.cells[col].value
                guard attr.length > 0 else { continue }
                let textRect = CGRect(
                    x: colX + padH,
                    y: rowY + padV,
                    width: max(0, colW - padH * 2),
                    height: max(0, rowH - padV * 2)
                )
                MarkdownTableMetricsEngine.drawText(attr, in: textRect, textSize: rowTextSizes[col])
            }
        }
    }

    @objc private func handleTap(_ gesture: UITapGestureRecognizer) {
        guard gesture.state == .ended, let table, let onOpenURL else { return }
        let point = gesture.location(in: self)
        guard let row = indexContaining(point.y, origins: metrics.rowOrigins, sizes: metrics.rowHeights),
              let col = indexContaining(point.x, origins: metrics.colOrigins, sizes: metrics.colWidths),
              row < table.rows.count,
              col < table.rows[row].cells.count else {
            return
        }
        let attr = table.rows[row].cells[col].value
        guard attr.length > 0 else { return }
        let padH = MarkdownTableMetricsEngine.cellPaddingH
        let padV = MarkdownTableMetricsEngine.cellPaddingV
        let textRect = CGRect(
            x: metrics.colOrigins[col] + padH,
            y: metrics.rowOrigins[row] + padV,
            width: max(0, metrics.colWidths[col] - padH * 2),
            height: max(0, metrics.rowHeights[row] - padV * 2)
        )
        if let url = MarkdownTableMetricsEngine.linkURL(
            in: attr,
            at: point,
            textRect: textRect,
            textSize: metrics.cellTextSizes[row][col]
        ) {
            onOpenURL(url)
        }
    }

    private func indexContaining(_ coord: CGFloat, origins: [CGFloat], sizes: [CGFloat]) -> Int? {
        for i in 0..<min(origins.count, sizes.count) {
            if coord >= origins[i] && coord <= origins[i] + sizes[i] {
                return i
            }
        }
        return nil
    }
}

@MainActor
private final class NativeMarkdownTableHostScrollView: UIScrollView {
    private let canvasView = NativeMarkdownTableCanvasView(frame: .zero)
    private var table: MarkdownTableData?
    private var isUserBubble = false
    private var lastAppliedKey = ""
    private var lastAppliedWidthBucket = -1
    private var lastAppliedUserBubble = false

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isOpaque = false
        showsVerticalScrollIndicator = false
        showsHorizontalScrollIndicator = true
        alwaysBounceVertical = false
        alwaysBounceHorizontal = false
        isDirectionalLockEnabled = true
        contentInsetAdjustmentBehavior = .never
        clipsToBounds = true
        addSubview(canvasView)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(table: MarkdownTableData, isUserBubble: Bool, onOpenURL: @escaping (URL) -> Void) {
        canvasView.onOpenURL = onOpenURL
        let keyChanged = (self.table?.key != table.key)
        let themeChanged = (self.isUserBubble != isUserBubble)
        self.table = table
        self.isUserBubble = isUserBubble
        if keyChanged {
            contentOffset = .zero
        }
        if keyChanged || themeChanged {
            lastAppliedKey = ""
            if bounds.width > 1 {
                applyLayout(forWidth: bounds.width)
            }
        }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        guard bounds.width > 1 else { return }
        applyLayout(forWidth: bounds.width)
    }

    private func applyLayout(forWidth width: CGFloat) {
        guard let table else { return }
        let bucket = Int((width * 2).rounded())
        if lastAppliedKey == table.key,
           lastAppliedWidthBucket == bucket,
           lastAppliedUserBubble == isUserBubble {
            return
        }
        lastAppliedKey = table.key
        lastAppliedWidthBucket = bucket
        lastAppliedUserBubble = isUserBubble

        let metrics = MarkdownTableMetricsEngine.metrics(
            for: table,
            containerWidth: width,
            expandToContainer: !isUserBubble
        )
        let targetSize = CGSize(width: metrics.contentWidth, height: metrics.totalHeight)
        if canvasView.frame.size != targetSize || canvasView.frame.origin != .zero {
            canvasView.frame = CGRect(origin: .zero, size: targetSize)
        }
        if contentSize != targetSize {
            contentSize = targetSize
        }
        let scrollable = metrics.contentWidth > width + 0.5
        if isScrollEnabled != scrollable {
            isScrollEnabled = scrollable
        }
        if bounces != scrollable {
            bounces = scrollable
        }
        canvasView.update(table: table, metrics: metrics, isUserBubble: isUserBubble)
    }
}

private struct NativeMarkdownTableScrollView: UIViewRepresentable {
    let table: MarkdownTableData
    let isUserBubble: Bool

    @Environment(\.openURL) private var openURL

    func makeUIView(context: Context) -> NativeMarkdownTableHostScrollView {
        let view = NativeMarkdownTableHostScrollView(frame: .zero)
        view.configure(table: table, isUserBubble: isUserBubble) { [openURL] url in
            openURL(url)
        }
        return view
    }

    func updateUIView(_ uiView: NativeMarkdownTableHostScrollView, context: Context) {
        uiView.configure(table: table, isUserBubble: isUserBubble) { [openURL] url in
            openURL(url)
        }
    }

    func sizeThatFits(
        _ proposal: ProposedViewSize,
        uiView: NativeMarkdownTableHostScrollView,
        context: Context
    ) -> CGSize? {
        guard let proposedWidth = proposal.width, proposedWidth.isFinite else {
            let metrics = MarkdownTableMetricsEngine.metrics(
                for: table,
                containerWidth: MarkdownTableMetricsEngine.fallbackContainerWidth,
                expandToContainer: !isUserBubble
            )
            return CGSize(width: metrics.contentWidth, height: metrics.totalHeight)
        }
        if proposedWidth <= 0 {
            return .zero
        }
        let metrics = MarkdownTableMetricsEngine.metrics(
            for: table,
            containerWidth: proposedWidth,
            expandToContainer: !isUserBubble
        )
        let resolvedWidth = isUserBubble ? min(proposedWidth, metrics.contentWidth) : proposedWidth
        // Always return the exact measured height regardless of `proposal.height` so
        // `VStack` and self-sizing cells can never compress the table onto following prose.
        return CGSize(width: resolvedWidth, height: metrics.totalHeight)
    }
}

private struct NativeMarkdownTableCardView: View, Equatable {
    let table: MarkdownTableData
    let isUserBubble: Bool

    static func == (lhs: NativeMarkdownTableCardView, rhs: NativeMarkdownTableCardView) -> Bool {
        lhs.isUserBubble == rhs.isUserBubble && lhs.table == rhs.table
    }

    var body: some View {
        NativeMarkdownTableScrollView(table: table, isUserBubble: isUserBubble)
            .fixedSize(horizontal: false, vertical: true)
            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .strokeBorder(
                        isUserBubble ? LeverTheme.userBubbleTableBorder : LeverTheme.hairlineStrong,
                        lineWidth: 0.5
                    )
            )
    }
}

/// Renders a GFM table via `NativeMarkdownTableCardView` at Frame-0 exact height, while keeping
/// Lever's stationary long-press edit menu (`复制` / `自由选择` / `全选` / `复制整轮`) with
/// in-place `UITextView` free selection across rows and columns.
private struct InlineSelectableTableBlockView: View {
    let table: MarkdownTableData
    let isUserBubble: Bool
    let foreground: Color

    @Environment(\.leverMarkdownMenuContext) private var menuContext
    @Environment(\.leverTimelineBeginInlineResize) private var beginInlineResize
    @State private var isSelectingInline = false
    @State private var initialSelectAll = false

    var body: some View {
        if isSelectingInline {
            let attr: NSAttributedString = table.flattenedAttributed?.value ?? {
                let style = NSMutableParagraphStyle()
                style.lineSpacing = 13.5 * 0.24
                return NSAttributedString(
                    string: table.plainFallback,
                    attributes: [
                        .font: UIFont.systemFont(ofSize: 13.5, weight: .regular),
                        .foregroundColor: UIColor(foreground),
                        .paragraphStyle: style,
                    ]
                )
            }()
            VStack(alignment: .leading, spacing: 6) {
                InlineSelectableTextView(
                    cacheKey: "\(table.key)#sel",
                    attributedText: attr,
                    isUserBubble: isUserBubble,
                    wrapsLines: true,
                    shrinkToFitWidth: isUserBubble,
                    initialSelectAll: initialSelectAll,
                    autoFocusOnAppear: true,
                    autoResignWhenSelectionClears: false,
                    onDidResignFirstResponder: {
                        exitInlineSelection()
                    }
                )
                HStack {
                    Spacer(minLength: 0)
                    Button(L("完成", "Done")) {
                        Haptics.light()
                        exitInlineSelection()
                    }
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(isUserBubble ? LeverTheme.userBubbleInk : LeverTheme.inkSecondary)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 4)
                    .background(
                        Capsule()
                            .fill(isUserBubble ? LeverTheme.userBubbleCodeBg : LeverTheme.surfacePill)
                    )
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, isUserBubble ? 0 : 8)
            .padding(.vertical, isUserBubble ? 0 : 6)
            .background {
                if !isUserBubble {
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .fill(LeverTheme.surfaceInset.opacity(0.65))
                }
            }
        } else {
            let copyText = (menuContext?.messageText.isEmpty == false) ? menuContext!.messageText : table.plainFallback
            NativeMarkdownTableCardView(table: table, isUserBubble: isUserBubble)
                .equatable()
                .modifier(
                    LeverTextEditMenuModifier(
                        text: copyText,
                        fullTurnText: menuContext?.fullTurnText,
                        fullTurnTextProvider: menuContext?.fullTurnTextProvider,
                        isUserBubble: isUserBubble,
                        isStreaming: false,
                        enabled: !table.plainFallback.isEmpty,
                        onInlineSelect: { selectAll in
                            beginInlineResize()
                            initialSelectAll = selectAll
                            isSelectingInline = true
                        },
                        injectMenuContext: false
                    )
                )
        }
    }

    private func exitInlineSelection() {
        guard isSelectingInline else { return }
        beginInlineResize()
        isSelectingInline = false
        initialSelectAll = false
    }
}

/// Renders remaining non-text blocks (LaTeX math, inline images, or tables containing math/images)
/// via `Textual.StructuredText`, switching that single block in-place into a native `UITextView`
/// if the user chooses `自由选择` or `全选` from its stationary long-press menu — with no modal sheet.
private struct InlineSelectableFallbackBlockView: View {
    let cacheKey: String
    let prepared: PreparedMarkdown
    let plainFallback: String
    let isUserBubble: Bool
    let foreground: Color
    let theme: StructuredText.HighlighterTheme
    let media: MarkdownMediaLoader
    let emptyEmojiLoader: MarkdownMediaLoader

    @Environment(\.leverMarkdownMenuContext) private var menuContext
    @Environment(\.leverTimelineBeginInlineResize) private var beginInlineResize
    @State private var isSelectingInline = false
    @State private var initialSelectAll = false
    @State private var fallbackAttributed: NSAttributedString?

    var body: some View {
        if isSelectingInline {
            let attr = fallbackAttributed ?? InlineMarkdownBuilder.buildFallbackAttributed(
                prepared: prepared,
                plainFallback: plainFallback,
                isUserBubble: isUserBubble,
                textColor: UIColor(foreground)
            )
            VStack(alignment: .leading, spacing: 6) {
                InlineSelectableTextView(
                    cacheKey: "\(cacheKey)#sel",
                    attributedText: attr,
                    isUserBubble: isUserBubble,
                    wrapsLines: true,
                    shrinkToFitWidth: isUserBubble,
                    initialSelectAll: initialSelectAll,
                    autoFocusOnAppear: true,
                    autoResignWhenSelectionClears: false,
                    onDidResignFirstResponder: {
                        exitInlineSelection()
                    }
                )
                HStack {
                    Spacer(minLength: 0)
                    Button(L("完成", "Done")) {
                        Haptics.light()
                        exitInlineSelection()
                    }
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(isUserBubble ? LeverTheme.userBubbleInk : LeverTheme.inkSecondary)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 4)
                    .background(
                        Capsule()
                            .fill(isUserBubble ? LeverTheme.userBubbleCodeBg : LeverTheme.surfacePill)
                    )
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, isUserBubble ? 0 : 8)
            .padding(.vertical, isUserBubble ? 0 : 6)
            .background {
                if !isUserBubble {
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .fill(LeverTheme.surfaceInset.opacity(0.65))
                }
            }
        } else {
            let copyText = (menuContext?.messageText.isEmpty == false) ? menuContext!.messageText : plainFallback
            StructuredText(prepared.source, parser: prepared)
                .textual.tableStyle(LeverTableStyle(isUserBubble: isUserBubble, selectable: true))
                .textual.imageAttachmentLoader(media)
                .textual.emojiAttachmentLoader(emptyEmojiLoader)
                .textual.highlighterTheme(theme)
                .fixedSize(horizontal: false, vertical: true)
                .hardenEmbeddedTextSelectionForScrolling()
                .modifier(
                    LeverTextEditMenuModifier(
                        text: copyText,
                        fullTurnText: menuContext?.fullTurnText,
                        fullTurnTextProvider: menuContext?.fullTurnTextProvider,
                        isUserBubble: isUserBubble,
                        isStreaming: false,
                        enabled: !plainFallback.isEmpty,
                        onInlineSelect: { selectAll in
                            beginInlineResize()
                            fallbackAttributed = InlineMarkdownBuilder.buildFallbackAttributed(
                                prepared: prepared,
                                plainFallback: plainFallback,
                                isUserBubble: isUserBubble,
                                textColor: UIColor(foreground)
                            )
                            initialSelectAll = selectAll
                            isSelectingInline = true
                        },
                        injectMenuContext: false
                    )
                )
        }
    }

    private func exitInlineSelection() {
        guard isSelectingInline else { return }
        beginInlineResize()
        isSelectingInline = false
        initialSelectAll = false
    }
}

// MARK: - Unified Lever Monochrome Textual Style

struct LeverStructuredTextStyle: StructuredText.Style {
    let isUserBubble: Bool

    var inlineStyle: InlineStyle {
        InlineStyle()
            .code(
                .monospaced,
                .fontScale(0.88),
                .backgroundColor(isUserBubble ? LeverTheme.userBubbleCodeBg : Color.primary.opacity(0.08))
            )
            .strong(.fontWeight(.semibold))
            .link(.foregroundColor(isUserBubble ? LeverTheme.userBubbleLink : LeverTheme.syncBlue))
    }

    var headingStyle: LeverHeadingStyle { LeverHeadingStyle() }
    var paragraphStyle: LeverParagraphStyle { LeverParagraphStyle(compact: isUserBubble) }
    var blockQuoteStyle: LeverBlockQuoteStyle { LeverBlockQuoteStyle(isUserBubble: isUserBubble) }
    var codeBlockStyle: LeverCodeBlockStyle { LeverCodeBlockStyle(isUserBubble: isUserBubble) }
    var listItemStyle: StructuredText.DefaultListItemStyle { .default }
    var unorderedListMarker: StructuredText.HierarchicalSymbolListMarker { .hierarchical(.disc, .circle, .square) }
    var orderedListMarker: StructuredText.DecimalListMarker { .decimal }
    var tableStyle: LeverTableStyle { LeverTableStyle(isUserBubble: isUserBubble) }
    var tableCellStyle: LeverTableCellStyle { LeverTableCellStyle(isUserBubble: isUserBubble) }
    var thematicBreakStyle: LeverThematicBreakStyle { LeverThematicBreakStyle(isUserBubble: isUserBubble) }
}

struct LeverThematicBreakStyle: StructuredText.ThematicBreakStyle {
    let isUserBubble: Bool

    func makeBody(configuration: Configuration) -> some View {
        if isUserBubble {
            Rectangle()
                .fill(LeverTheme.userBubbleTableDivider)
                .frame(height: 1)
                .textual.blockSpacing(.fontScaled(top: 1.2, bottom: 1.2))
        } else {
            StructuredText.DividerThematicBreakStyle.divider.makeBody(configuration: configuration)
        }
    }
}

struct LeverParagraphStyle: StructuredText.ParagraphStyle {
    let compact: Bool

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .textual.lineSpacing(.fontScaled(0.28))
            .textual.blockSpacing(.init(top: 0, bottom: compact ? 6 : 10))
    }
}

struct LeverHeadingStyle: StructuredText.HeadingStyle {
    private static let scales: [CGFloat] = [1.24, 1.14, 1.06, 1.0, 0.95, 0.92]

    func makeBody(configuration: Configuration) -> some View {
        let idx = max(0, min(configuration.headingLevel - 1, Self.scales.count - 1))
        configuration.label
            .textual.fontScale(Self.scales[idx])
            .fontWeight(.semibold)
            .textual.lineSpacing(.fontScaled(0.18))
            .textual.blockSpacing(.init(top: configuration.headingLevel <= 2 ? 12 : 8, bottom: 6))
    }
}

struct LeverBlockQuoteStyle: StructuredText.BlockQuoteStyle {
    let isUserBubble: Bool

    func makeBody(configuration: Configuration) -> some View {
        HStack(alignment: .top, spacing: 10) {
            RoundedRectangle(cornerRadius: 1.5, style: .continuous)
                .fill(isUserBubble ? LeverTheme.userBubbleInk.opacity(0.45) : LeverTheme.hairlineStrong)
                .frame(width: 3)
            configuration.label
                .foregroundStyle(isUserBubble ? LeverTheme.userBubbleInk.opacity(0.86) : LeverTheme.inkSecondary)
        }
        .textual.blockSpacing(.init(top: 2, bottom: 10))
    }
}

struct LeverCodeBlockStyle: StructuredText.CodeBlockStyle {
    let isUserBubble: Bool

    func makeBody(configuration: Configuration) -> some View {
        LeverCodeBlockBody(configuration: configuration, isUserBubble: isUserBubble)
            .textual.blockSpacing(.init(top: 4, bottom: 12))
    }
}

private struct LeverCodeBlockBody: View {
    let configuration: StructuredText.CodeBlockStyleConfiguration
    let isUserBubble: Bool
    @Environment(\.leverTimelineBeginInlineResize) private var beginInlineResize
    @State private var copied = false
    @State private var wrapLines = false

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            CodeBlockHeaderBar(
                language: languageLabel,
                wrapLines: $wrapLines,
                copied: copied,
                onBeforeWrapToggle: {
                    beginInlineResize()
                },
                onCopy: {
                    configuration.codeBlock.copyToPasteboard()
                    Haptics.light()
                    copied = true
                    DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) {
                        copied = false
                    }
                }
            )

            Rectangle()
                .fill(LeverTheme.hairline)
                .frame(height: 0.5)

            if wrapLines {
                configuration.label
                    .textual.lineSpacing(.fontScaled(0.24))
                    .textual.fontScale(0.84)
                    .monospaced()
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .multilineTextAlignment(.leading)
                    .fixedSize(horizontal: false, vertical: true)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(11)
            } else {
                MeasuredHorizontalScrollView(showsIndicators: false) { containerWidth in
                    configuration.label
                        .textual.lineSpacing(.fontScaled(0.24))
                        .textual.fontScale(0.84)
                        .monospaced()
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .multilineTextAlignment(.leading)
                        .fixedSize(horizontal: true, vertical: true)
                        .frame(minWidth: containerWidth, alignment: .leading)
                        .padding(11)
                }
            }
        }
        .background(isUserBubble ? LeverTheme.surfaceElevated : LeverTheme.surfaceInset)
        .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 11, style: .continuous)
                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
        )
    }

    private var languageLabel: String {
        let trimmed = (configuration.languageHint ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? "code" : trimmed
    }
}

/// Overflow keeps selection in scrolling content coordinates. Bind the measured height
/// to the outer view as well so fallback blocks (math-in-tables, fallback code blocks)
/// reserve exact space inside `StructuredText` without collapsing under `fixedSize(vertical: true)`.
private struct MeasuredHorizontalScrollView<Content: View>: View {
    let showsIndicators: Bool
    @ViewBuilder let content: (_ containerWidth: CGFloat?) -> Content

    @State private var contentHeight: CGFloat?

    init(
        showsIndicators: Bool = true,
        @ViewBuilder content: @escaping (_ containerWidth: CGFloat?) -> Content
    ) {
        self.showsIndicators = showsIndicators
        self.content = content
    }

    var body: some View {
        Overflow { state in
            content(state.containerWidth)
                .fixedSize(horizontal: false, vertical: true)
                .onGeometryChange(for: CGFloat.self, of: \.size.height) { newHeight in
                    let rounded = ceil(newHeight)
                    if rounded > 0, abs((contentHeight ?? 0) - rounded) > 0.5 {
                        contentHeight = rounded
                    }
                }
        }
        .scrollIndicators(showsIndicators ? .automatic : .hidden, axes: .horizontal)
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
        .frame(height: contentHeight, alignment: .top)
        .clipped()
    }
}

private struct LeverTableCellMaxWidthKey: EnvironmentKey {
    static let defaultValue: CGFloat = 212
}

private extension EnvironmentValues {
    var leverTableCellMaxWidth: CGFloat {
        get { self[LeverTableCellMaxWidthKey.self] }
        set { self[LeverTableCellMaxWidthKey.self] = newValue }
    }
}

/// Bounds each table cell's width inside a horizontal scroll container so short columns stay
/// compact while long prose cells wrap cleanly instead of stretching into a single wide ribbon.
private struct BoundedTableCellLayout: Layout {
    let minWidth: CGFloat
    let maxWidth: CGFloat

    func sizeThatFits(
        proposal: ProposedViewSize,
        subviews: Subviews,
        cache: inout ()
    ) -> CGSize {
        guard let subview = subviews.first else { return .zero }
        let ideal = subview.sizeThatFits(.unspecified)
        let boundedIdeal = min(max(ideal.width, minWidth), maxWidth)

        let targetWidth: CGFloat
        if let proposedWidth = proposal.width, proposedWidth.isFinite {
            if proposedWidth <= 0 {
                targetWidth = min(ideal.width, minWidth)
            } else {
                targetWidth = min(proposedWidth, maxWidth)
            }
        } else {
            targetWidth = boundedIdeal
        }

        let fitted = subview.sizeThatFits(
            ProposedViewSize(width: targetWidth, height: proposal.height)
        )
        let width: CGFloat
        if let proposedWidth = proposal.width, proposedWidth.isFinite {
            width = min(max(fitted.width, min(minWidth, proposedWidth)), maxWidth)
        } else {
            width = max(fitted.width, minWidth)
        }
        return CGSize(width: width, height: fitted.height)
    }

    func placeSubviews(
        in bounds: CGRect,
        proposal: ProposedViewSize,
        subviews: Subviews,
        cache: inout ()
    ) {
        guard let subview = subviews.first else { return }
        subview.place(
            at: bounds.origin,
            anchor: .topLeading,
            proposal: ProposedViewSize(width: bounds.width, height: bounds.height)
        )
    }
}

struct LeverTableCellStyle: StructuredText.TableCellStyle {
    let isUserBubble: Bool
    @Environment(\.leverTableCellMaxWidth) private var maxCellWidth

    func makeBody(configuration: Configuration) -> some View {
        BoundedTableCellLayout(minWidth: 44, maxWidth: maxCellWidth) {
            configuration.label
                .font(.system(size: 12.5, weight: configuration.row == 0 ? .semibold : .regular))
                .monospacedDigit()
                .foregroundStyle(
                    isUserBubble
                        ? LeverTheme.userBubbleInk.opacity(configuration.row == 0 ? 1.0 : 0.90)
                        : (configuration.row == 0 ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                )
                .textual.lineSpacing(.fontScaled(0.24))
                .padding(.horizontal, 10)
                .padding(.vertical, 8)
        }
    }
}

struct LeverTableStyle: StructuredText.TableStyle {
    let isUserBubble: Bool
    var selectable = false
    private static let borderWidth: CGFloat = 0.5

    @ViewBuilder
    func makeBody(configuration: Configuration) -> some View {
        let table = MeasuredHorizontalScrollView { containerWidth in
            // Bound individual cells rather than capping total table width so multi-column
            // tables stay readable and scroll horizontally instead of crushing columns.
            // Default to a standard iPhone message column width (~326pt -> 212pt max cell width)
            // so initial layout matches real iPhone width instead of starting wider and growing taller.
            let cellMaxWidth = min(max((containerWidth ?? 326) * 0.65, 210), 280)
            configuration.label
                .environment(\.leverTableCellMaxWidth, cellMaxWidth)
                .fixedSize(horizontal: false, vertical: true)
                .frame(minWidth: containerWidth, alignment: .leading)
                .textual.tableBackground { layout in
                    Canvas { context, _ in
                        if layout.numberOfRows > 0 {
                            let headerFill = isUserBubble ? LeverTheme.userBubbleTableHeader : LeverTheme.surfaceInset
                            context.fill(
                                Path(layout.rowBounds(0).integral),
                                with: .style(headerFill)
                            )
                        }
                    }
                }
                .textual.tableOverlay { layout in
                    Canvas { context, _ in
                        let lineColor = isUserBubble ? LeverTheme.userBubbleTableDivider : LeverTheme.hairline
                        for divider in layout.dividers() {
                            context.fill(
                                Path(divider),
                                with: .style(lineColor)
                            )
                        }
                    }
                }
                .padding(Self.borderWidth)
                .background(isUserBubble ? LeverTheme.userBubbleTableBg : LeverTheme.surface)
                .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .strokeBorder(isUserBubble ? LeverTheme.userBubbleTableBorder : LeverTheme.hairlineStrong, lineWidth: Self.borderWidth)
                )
        }
        .textual.tableCellSpacing(horizontal: Self.borderWidth, vertical: Self.borderWidth)
        .textual.blockSpacing(.init(top: 4, bottom: 12))

        if selectable {
            table.textual.textSelection(.enabled)
        } else {
            table
        }
    }
}
