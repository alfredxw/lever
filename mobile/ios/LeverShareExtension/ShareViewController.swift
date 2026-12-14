import Foundation
import ImageIO
import ObjectiveC
import SwiftUI
import UIKit
import UniformTypeIdentifiers

@objc(ShareViewController)
final class ShareViewController: UIViewController {
    private let state = ShareHandoffViewModel()
    private var hasAppeared = false
    private var didStartExtraction = false
    private var pendingHandoffURL: URL?
    private var stagedBatchId: String?

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .clear

        let host = UIHostingController(rootView: ShareHandoffCardView(
            model: state,
            onOpenHostApp: { [weak self] url in
                self?.openHostApp(url)
            },
            onCancel: { [weak self] in
                self?.cancelAndCleanup()
            }
        ))
        host.view.backgroundColor = .clear
        host.view.translatesAutoresizingMaskIntoConstraints = false
        addChild(host)
        view.addSubview(host.view)
        NSLayoutConstraint.activate([
            host.view.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            host.view.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            host.view.topAnchor.constraint(equalTo: view.topAnchor),
            host.view.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
        host.didMove(toParent: self)

        startExtractionIfNeeded()
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        hasAppeared = true
        if let url = pendingHandoffURL {
            pendingHandoffURL = nil
            openHostApp(url)
        }
    }

    private func startExtractionIfNeeded() {
        guard !didStartExtraction else { return }
        didStartExtraction = true

        let inputItems = (extensionContext?.inputItems as? [NSExtensionItem]) ?? []
        let providers: [NSItemProvider] = inputItems.flatMap { $0.attachments ?? [] }
        let attributedTexts: [String] = inputItems.compactMap { item in
            let text = item.attributedContentText?.string.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return text.isEmpty ? nil : text
        }

        Task { [weak self] in
            guard let self else { return }
            let result = await SharePayloadExtractor.extract(
                providers: providers,
                fallbackTexts: attributedTexts
            )
            await MainActor.run {
                switch result {
                case .success(let batch):
                    self.stagedBatchId = batch.id
                    guard let url = LeverSharedInboxStore.shareHandoffURL(batchId: batch.id) else {
                        self.state.phase = .failed(L("无法生成应用跳转链接", "Unable to build app handoff link"))
                        return
                    }
                    self.state.phase = .opening(url)
                    if self.hasAppeared {
                        self.openHostApp(url)
                    } else {
                        self.pendingHandoffURL = url
                    }
                case .failure(let err):
                    self.state.phase = .failed(err.localizedDescription)
                }
            }
        }
    }

    private var openFallbackTask: Task<Void, Never>?

    private func openHostApp(_ url: URL) {
        openFallbackTask?.cancel()
        openFallbackTask = Task { @MainActor [weak self] in
            try? await Task.sleep(nanoseconds: 2_200_000_000)
            guard !Task.isCancelled, let self else { return }
            if case .opening = self.state.phase {
                self.state.phase = .manualOpen(url)
            }
        }

        let dispatched = openViaResponderChain(url) { [weak self] success in
            Task { @MainActor [weak self] in
                guard let self else { return }
                self.openFallbackTask?.cancel()
                self.openFallbackTask = nil
                if success {
                    try? await Task.sleep(nanoseconds: 120_000_000)
                    self.extensionContext?.completeRequest(returningItems: nil)
                } else {
                    self.state.phase = .manualOpen(url)
                }
            }
        }
        if !dispatched {
            extensionContext?.open(url) { [weak self] success in
                Task { @MainActor [weak self] in
                    guard let self else { return }
                    self.openFallbackTask?.cancel()
                    self.openFallbackTask = nil
                    if success {
                        self.extensionContext?.completeRequest(returningItems: nil)
                    } else {
                        self.state.phase = .manualOpen(url)
                    }
                }
            }
        }
    }

    /// Invokes iOS 18+ non-deprecated `UIApplication.open(_:options:completionHandler:)`
    /// across the responder chain without touching the deprecated 1-arg `openURL:`.
    private func openViaResponderChain(_ url: URL, completion: @escaping @Sendable (Bool) -> Void) -> Bool {
        typealias OpenURLIMP = @convention(c) (
            AnyObject,
            Selector,
            NSURL,
            NSDictionary,
            (@convention(block) (Bool) -> Void)?
        ) -> Void

        let selector = NSSelectorFromString("openURL:options:completionHandler:")
        var responder: UIResponder? = self
        while let current = responder {
            if current.responds(to: selector),
               let imp = class_getMethodImplementation(type(of: current), selector) {
                let fn = unsafeBitCast(imp, to: OpenURLIMP.self)
                fn(current, selector, url as NSURL, [:] as NSDictionary) { success in
                    completion(success)
                }
                return true
            }
            responder = current.next
        }
        return false
    }

    private func cancelAndCleanup() {
        if let batchId = stagedBatchId {
            stagedBatchId = nil
            LeverSharedInboxStore.deleteBatch(id: batchId)
        }
        extensionContext?.cancelRequest(withError: CocoaError(.userCancelled))
    }
}

// MARK: - Minimal Translucent Handoff Card UI

@Observable
@MainActor
private final class ShareHandoffViewModel {
    enum Phase {
        case preparing
        case opening(URL)
        case manualOpen(URL)
        case failed(String)
    }

    var phase: Phase = .preparing
}

private struct ShareHandoffCardView: View {
    var model: ShareHandoffViewModel
    let onOpenHostApp: (URL) -> Void
    let onCancel: () -> Void

    var body: some View {
        ZStack {
            Color.black.opacity(0.22)
                .ignoresSafeArea()
                .onTapGesture {
                    if case .failed = model.phase {
                        onCancel()
                    }
                }

            VStack(spacing: 14) {
                switch model.phase {
                case .preparing:
                    ProgressView()
                        .controlSize(.regular)
                    Text(L("正在准备分享内容…", "Preparing shared items…"))
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(.primary)

                case .opening:
                    ProgressView()
                        .controlSize(.regular)
                    Text(L("正在打开 Lever…", "Opening Lever…"))
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(.primary)

                case .manualOpen(let url):
                    Image(systemName: "arrow.up.forward.app.fill")
                        .font(.system(size: 26, weight: .semibold))
                        .foregroundStyle(.primary)
                    Text(L("前往 Lever 选择接收的 Agent", "Continue in Lever to choose an Agent"))
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(.primary)
                        .multilineTextAlignment(.center)
                    HStack(spacing: 10) {
                        Button(L("取消", "Cancel"), role: .cancel) {
                            onCancel()
                        }
                        .buttonStyle(.bordered)
                        .buttonBorderShape(.capsule)

                        Button(L("打开 Lever", "Open Lever")) {
                            onOpenHostApp(url)
                        }
                        .buttonStyle(.borderedProminent)
                        .buttonBorderShape(.capsule)
                        .tint(.primary)
                    }

                case .failed(let message):
                    Image(systemName: "exclamationmark.triangle.fill")
                        .font(.system(size: 24, weight: .semibold))
                        .foregroundStyle(.secondary)
                    Text(message)
                        .font(.system(size: 14, weight: .medium))
                        .foregroundStyle(.primary)
                        .multilineTextAlignment(.center)
                    Button(L("关闭", "Close")) {
                        onCancel()
                    }
                    .buttonStyle(.bordered)
                    .buttonBorderShape(.capsule)
                }
            }
            .padding(.horizontal, 24)
            .padding(.vertical, 20)
            .frame(minWidth: 210, maxWidth: 290)
            .background(.ultraThinMaterial, in: RoundedRectangle(cornerRadius: 24, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 24, style: .continuous)
                    .strokeBorder(Color.primary.opacity(0.10), lineWidth: 0.5)
            )
            .shadow(color: Color.black.opacity(0.18), radius: 20, x: 0, y: 10)
            .padding(24)
        }
    }
}

// MARK: - Memory-Safe Attachment Extractor

private enum ShareExtractionError: LocalizedError {
    case appGroupUnavailable
    case emptyContent

    var errorDescription: String? {
        switch self {
        case .appGroupUnavailable:
            return L("无法访问 Lever 共享存储空间", "Unable to access Lever shared container")
        case .emptyContent:
            return L("未检测到可分享的图片或内容", "No supported image or content found")
        }
    }
}

private enum SharePayloadExtractor {
    private static let maxFileBytes: Int64 = 200 << 20

    static func extract(
        providers: [NSItemProvider],
        fallbackTexts: [String]
    ) async -> Result<SharedInboxBatch, Error> {
        let batchId = UUID().uuidString.lowercased()
        LeverSharedInboxStore.pruneExpiredBatches(excluding: [batchId])

        let batchDir: URL
        do {
            batchDir = try LeverSharedInboxStore.makeBatchDirectory(id: batchId)
        } catch {
            return .failure(ShareExtractionError.appGroupUnavailable)
        }

        var stagedItems: [SharedInboxItem] = []
        var truncatedCount = 0
        var textParts: [String] = []
        var seenText = Set<String>()

        func appendText(_ raw: String?) {
            let trimmed = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty, seenText.insert(trimmed).inserted else { return }
            textParts.append(trimmed)
        }

        for (idx, provider) in providers.enumerated() {
            let orderIndex = idx + 1
            let isImageProvider = provider.hasItemConformingToTypeIdentifier(UTType.image.identifier)
            let isVideoProvider = !isImageProvider && (
                provider.hasItemConformingToTypeIdentifier(UTType.movie.identifier)
                    || provider.hasItemConformingToTypeIdentifier(UTType.video.identifier)
            )
            let isFileProvider = !isImageProvider && !isVideoProvider
                && provider.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier)
            let isWebURLProvider = !isImageProvider && !isVideoProvider && !isFileProvider
                && provider.hasItemConformingToTypeIdentifier(UTType.url.identifier)
            let isTextProvider = !isImageProvider && !isVideoProvider && !isFileProvider && !isWebURLProvider
                && provider.hasItemConformingToTypeIdentifier(UTType.plainText.identifier)
            let isGenericDataProvider = !isImageProvider && !isVideoProvider && !isFileProvider && !isWebURLProvider && !isTextProvider
                && provider.hasItemConformingToTypeIdentifier(UTType.data.identifier)

            if isImageProvider {
                guard stagedItems.count < LeverSharedInboxStore.maxItems else {
                    truncatedCount += 1
                    continue
                }
                if let item = await stageImage(provider: provider, batchDir: batchDir, index: orderIndex) {
                    stagedItems.append(item)
                }
            } else if isVideoProvider {
                guard stagedItems.count < LeverSharedInboxStore.maxItems else {
                    truncatedCount += 1
                    continue
                }
                let typeId = provider.hasItemConformingToTypeIdentifier(UTType.movie.identifier)
                    ? UTType.movie.identifier
                    : UTType.video.identifier
                if let item = await stageFileRepresentation(
                    provider: provider,
                    typeIdentifier: typeId,
                    forcedKind: .video,
                    batchDir: batchDir,
                    index: orderIndex
                ) {
                    stagedItems.append(item)
                }
            } else if isFileProvider {
                guard stagedItems.count < LeverSharedInboxStore.maxItems else {
                    truncatedCount += 1
                    continue
                }
                if let item = await stageFileURL(provider: provider, batchDir: batchDir, index: orderIndex) {
                    stagedItems.append(item)
                }
            } else if isWebURLProvider {
                if let loaded = await loadURLOrFile(provider: provider, batchDir: batchDir, index: orderIndex) {
                    switch loaded {
                    case .file(let item):
                        if stagedItems.count < LeverSharedInboxStore.maxItems {
                            stagedItems.append(item)
                        } else {
                            if let extraURL = LeverSharedInboxStore.fileURL(batchId: batchId, storedFileName: item.storedFileName) {
                                try? FileManager.default.removeItem(at: extraURL)
                            }
                            truncatedCount += 1
                        }
                    case .webURL(let text):
                        appendText(text)
                    }
                }
            } else if isTextProvider {
                if let str = await loadPlainText(provider: provider) {
                    appendText(str)
                }
            } else if isGenericDataProvider {
                guard stagedItems.count < LeverSharedInboxStore.maxItems else {
                    truncatedCount += 1
                    continue
                }
                if let item = await stageFileRepresentation(
                    provider: provider,
                    typeIdentifier: UTType.data.identifier,
                    forcedKind: nil,
                    batchDir: batchDir,
                    index: orderIndex
                ) {
                    stagedItems.append(item)
                }
            }
        }

        if stagedItems.isEmpty && textParts.isEmpty {
            for fallback in fallbackTexts {
                appendText(fallback)
            }
        }

        let combinedText = textParts.isEmpty ? nil : textParts.joined(separator: "\n")
        let batch = SharedInboxBatch(
            id: batchId,
            items: stagedItems,
            sharedText: combinedText,
            truncatedCount: truncatedCount
        )
        guard batch.hasContent else {
            LeverSharedInboxStore.deleteBatch(id: batchId)
            return .failure(ShareExtractionError.emptyContent)
        }
        do {
            try LeverSharedInboxStore.saveBatch(batch)
            return .success(batch)
        } catch {
            LeverSharedInboxStore.deleteBatch(id: batchId)
            return .failure(error)
        }
    }

    // MARK: - Image Staging (File-First to Stay Under Share Extension RAM Budget)

    private static func stageImage(
        provider: NSItemProvider,
        batchDir: URL,
        index: Int
    ) async -> SharedInboxItem? {
        if let staged = await stageFileRepresentation(
            provider: provider,
            typeIdentifier: UTType.image.identifier,
            forcedKind: .image,
            batchDir: batchDir,
            index: index
        ) {
            return staged
        }

        // Fallback for in-memory UIImage / Data providers (e.g. screenshot markup sheet).
        let rawObj: NSSecureCoding? = await withCheckedContinuation { cont in
            provider.loadItem(forTypeIdentifier: UTType.image.identifier, options: nil) { item, _ in
                cont.resume(returning: item)
            }
        }
        guard let rawObj else { return nil }

        if let url = rawObj as? URL {
            return copyFileIntoBatch(
                sourceURL: url,
                suggestedName: provider.suggestedName,
                forcedKind: .image,
                preferredTypeId: provider.registeredTypeIdentifiers.first,
                batchDir: batchDir,
                index: index
            )
        }

        if let image = rawObj as? UIImage {
            return writeUIImageIntoBatch(
                image: image,
                suggestedName: provider.suggestedName,
                batchDir: batchDir,
                index: index
            )
        }

        if let data = rawObj as? Data, !data.isEmpty {
            return writeImageDataIntoBatch(
                data: data,
                suggestedName: provider.suggestedName,
                preferredTypeId: provider.registeredTypeIdentifiers.first,
                batchDir: batchDir,
                index: index
            )
        }

        return nil
    }

    private static func stageFileRepresentation(
        provider: NSItemProvider,
        typeIdentifier: String,
        forcedKind: SharedInboxItem.Kind?,
        batchDir: URL,
        index: Int
    ) async -> SharedInboxItem? {
        let suggestedName = provider.suggestedName
        let preferredTypeId = provider.registeredTypeIdentifiers.first ?? typeIdentifier
        return await withCheckedContinuation { cont in
            provider.loadFileRepresentation(forTypeIdentifier: typeIdentifier) { tempURL, _ in
                guard let tempURL else {
                    cont.resume(returning: nil)
                    return
                }
                let staged = copyFileIntoBatch(
                    sourceURL: tempURL,
                    suggestedName: suggestedName,
                    forcedKind: forcedKind,
                    preferredTypeId: preferredTypeId,
                    batchDir: batchDir,
                    index: index
                )
                cont.resume(returning: staged)
            }
        }
    }

    private static func stageFileURL(
        provider: NSItemProvider,
        batchDir: URL,
        index: Int
    ) async -> SharedInboxItem? {
        if let staged = await stageFileRepresentation(
            provider: provider,
            typeIdentifier: UTType.fileURL.identifier,
            forcedKind: nil,
            batchDir: batchDir,
            index: index
        ) {
            return staged
        }

        let rawObj: NSSecureCoding? = await withCheckedContinuation { cont in
            provider.loadItem(forTypeIdentifier: UTType.fileURL.identifier, options: nil) { item, _ in
                cont.resume(returning: item)
            }
        }
        guard let url = resolveURL(from: rawObj), url.isFileURL else { return nil }
        return copyFileIntoBatch(
            sourceURL: url,
            suggestedName: provider.suggestedName,
            forcedKind: nil,
            preferredTypeId: provider.registeredTypeIdentifiers.first,
            batchDir: batchDir,
            index: index
        )
    }

    private enum LoadedURLResult {
        case file(SharedInboxItem)
        case webURL(String)
    }

    private static func loadURLOrFile(
        provider: NSItemProvider,
        batchDir: URL,
        index: Int
    ) async -> LoadedURLResult? {
        let rawObj: NSSecureCoding? = await withCheckedContinuation { cont in
            provider.loadItem(forTypeIdentifier: UTType.url.identifier, options: nil) { item, _ in
                cont.resume(returning: item)
            }
        }
        guard let url = resolveURL(from: rawObj) else { return nil }
        if url.isFileURL {
            if let item = copyFileIntoBatch(
                sourceURL: url,
                suggestedName: provider.suggestedName,
                forcedKind: nil,
                preferredTypeId: provider.registeredTypeIdentifiers.first,
                batchDir: batchDir,
                index: index
            ) {
                return .file(item)
            }
            return nil
        }
        let abs = url.absoluteString.trimmingCharacters(in: .whitespacesAndNewlines)
        return abs.isEmpty ? nil : .webURL(abs)
    }

    private static func loadPlainText(provider: NSItemProvider) async -> String? {
        let rawObj: NSSecureCoding? = await withCheckedContinuation { cont in
            provider.loadItem(forTypeIdentifier: UTType.plainText.identifier, options: nil) { item, _ in
                cont.resume(returning: item)
            }
        }
        if let str = rawObj as? String { return str }
        if let ns = rawObj as? NSString { return ns as String }
        if let data = rawObj as? Data, let str = String(data: data, encoding: .utf8) { return str }
        return nil
    }

    private static func resolveURL(from item: NSSecureCoding?) -> URL? {
        if let url = item as? URL { return url }
        if let str = item as? String { return URL(string: str) }
        if let data = item as? Data, let str = String(data: data, encoding: .utf8) {
            return URL(string: str.trimmingCharacters(in: .whitespacesAndNewlines))
        }
        return nil
    }

    // MARK: - File Copy & Header-Only Image Dimension Inspection

    private static func copyFileIntoBatch(
        sourceURL: URL,
        suggestedName: String?,
        forcedKind: SharedInboxItem.Kind?,
        preferredTypeId: String?,
        batchDir: URL,
        index: Int
    ) -> SharedInboxItem? {
        let scoped = sourceURL.startAccessingSecurityScopedResource()
        defer { if scoped { sourceURL.stopAccessingSecurityScopedResource() } }

        let fm = FileManager.default
        let rawExt = sourceURL.pathExtension.lowercased()
        let inferredUTType = (!rawExt.isEmpty ? UTType(filenameExtension: rawExt) : nil)
            ?? preferredTypeId.flatMap { UTType($0) }
        let resolvedExt: String = {
            if !rawExt.isEmpty { return rawExt }
            if let ext = inferredUTType?.preferredFilenameExtension?.lowercased(), !ext.isEmpty {
                return ext
            }
            switch forcedKind {
            case .image: return "jpg"
            case .video: return "mov"
            default: return "bin"
            }
        }()

        let kind: SharedInboxItem.Kind = {
            if let forcedKind { return forcedKind }
            if LeverSharedInboxStore.imageExtensions.contains(resolvedExt)
                || inferredUTType?.conforms(to: .image) == true {
                return .image
            }
            if LeverSharedInboxStore.videoExtensions.contains(resolvedExt)
                || inferredUTType?.conforms(to: .movie) == true
                || inferredUTType?.conforms(to: .video) == true {
                return .video
            }
            return .file
        }()

        let stamp = Int(Date().timeIntervalSince1970)
        let fallbackBase: String = {
            switch kind {
            case .image: return "IMG_\(stamp)_\(index)"
            case .video: return "VID_\(stamp)_\(index)"
            case .file: return "FILE_\(stamp)_\(index)"
            }
        }()
        let rawNameCandidate: String = {
            let fromURL = sourceURL.lastPathComponent
            if !fromURL.isEmpty && !fromURL.hasPrefix("CFNetwork") {
                return fromURL
            }
            return suggestedName ?? ""
        }()
        let displayName = LeverSharedInboxStore.sanitizedDisplayFileName(
            rawNameCandidate,
            fallbackBase: fallbackBase,
            fallbackExt: resolvedExt
        )

        let itemId = UUID().uuidString.lowercased()
        let storedFileName = "\(index)_\(itemId.prefix(8)).\(resolvedExt)"
        let destURL = batchDir.appendingPathComponent(storedFileName, isDirectory: false)

        do {
            if fm.fileExists(atPath: destURL.path) {
                try fm.removeItem(at: destURL)
            }
            try fm.copyItem(at: sourceURL, to: destURL)
            try? fm.setAttributes(
                [.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication],
                ofItemAtPath: destURL.path
            )
            let attrs = try fm.attributesOfItem(atPath: destURL.path)
            let size = (attrs[.size] as? NSNumber)?.int64Value ?? 0
            guard size > 0, size <= maxFileBytes else {
                try? fm.removeItem(at: destURL)
                return nil
            }
            let dims: (Int, Int)? = (kind == .image) ? imagePixelDimensions(at: destURL) : nil
            return SharedInboxItem(
                id: itemId,
                kind: kind,
                fileName: displayName,
                storedFileName: storedFileName,
                fileSize: size,
                pixelWidth: dims?.0,
                pixelHeight: dims?.1,
                mediaType: inferredUTType?.preferredMIMEType
            )
        } catch {
            try? fm.removeItem(at: destURL)
            return nil
        }
    }

    private static func writeUIImageIntoBatch(
        image: UIImage,
        suggestedName: String?,
        batchDir: URL,
        index: Int
    ) -> SharedInboxItem? {
        let stamp = Int(Date().timeIntervalSince1970)
        let encoded: (data: Data, ext: String, mime: String)? = {
            if let png = image.pngData(), png.count <= 4_000_000 {
                return (png, "png", "image/png")
            }
            if let jpg = image.jpegData(compressionQuality: 0.88) {
                return (jpg, "jpg", "image/jpeg")
            }
            if let png = image.pngData() {
                return (png, "png", "image/png")
            }
            return nil
        }()
        guard let encoded, !encoded.data.isEmpty else { return nil }

        let displayName = LeverSharedInboxStore.sanitizedDisplayFileName(
            suggestedName ?? "",
            fallbackBase: "Screenshot_\(stamp)_\(index)",
            fallbackExt: encoded.ext
        )
        let itemId = UUID().uuidString.lowercased()
        let storedFileName = "\(index)_\(itemId.prefix(8)).\(encoded.ext)"
        let destURL = batchDir.appendingPathComponent(storedFileName, isDirectory: false)
        do {
            try encoded.data.write(to: destURL, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
            let w = Int((image.size.width * image.scale).rounded())
            let h = Int((image.size.height * image.scale).rounded())
            return SharedInboxItem(
                id: itemId,
                kind: .image,
                fileName: displayName,
                storedFileName: storedFileName,
                fileSize: Int64(encoded.data.count),
                pixelWidth: w > 0 ? w : nil,
                pixelHeight: h > 0 ? h : nil,
                mediaType: encoded.mime
            )
        } catch {
            try? FileManager.default.removeItem(at: destURL)
            return nil
        }
    }

    private static func writeImageDataIntoBatch(
        data: Data,
        suggestedName: String?,
        preferredTypeId: String?,
        batchDir: URL,
        index: Int
    ) -> SharedInboxItem? {
        let utType = preferredTypeId.flatMap { UTType($0) }
        let ext = utType?.preferredFilenameExtension?.lowercased() ?? "jpg"
        let stamp = Int(Date().timeIntervalSince1970)
        let displayName = LeverSharedInboxStore.sanitizedDisplayFileName(
            suggestedName ?? "",
            fallbackBase: "IMG_\(stamp)_\(index)",
            fallbackExt: ext
        )
        let itemId = UUID().uuidString.lowercased()
        let storedFileName = "\(index)_\(itemId.prefix(8)).\(ext)"
        let destURL = batchDir.appendingPathComponent(storedFileName, isDirectory: false)
        do {
            try data.write(to: destURL, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
            let dims = imagePixelDimensions(at: destURL)
            return SharedInboxItem(
                id: itemId,
                kind: .image,
                fileName: displayName,
                storedFileName: storedFileName,
                fileSize: Int64(data.count),
                pixelWidth: dims?.0,
                pixelHeight: dims?.1,
                mediaType: utType?.preferredMIMEType ?? "image/jpeg"
            )
        } catch {
            try? FileManager.default.removeItem(at: destURL)
            return nil
        }
    }

    /// Reads image pixel dimensions strictly from file metadata headers without decoding pixels.
    private static func imagePixelDimensions(at url: URL) -> (Int, Int)? {
        guard let src = CGImageSourceCreateWithURL(url as CFURL, nil),
              let props = CGImageSourceCopyPropertiesAtIndex(src, 0, nil) as? [CFString: Any],
              let w = props[kCGImagePropertyPixelWidth] as? Int,
              let h = props[kCGImagePropertyPixelHeight] as? Int,
              w > 0, h > 0 else {
            return nil
        }
        let orientation = (props[kCGImagePropertyOrientation] as? Int) ?? 1
        if (5...8).contains(orientation) {
            return (h, w)
        }
        return (w, h)
    }
}
