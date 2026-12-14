import Foundation

/// File-based App Group staging store shared between `LeverShareExtension` and the main
/// `Lever` app. Keeps the Share Extension lightweight and avoids cross-process SQLite locks.
struct SharedInboxItem: Codable, Sendable, Identifiable, Equatable {
    enum Kind: String, Codable, Sendable, Equatable {
        case image
        case video
        case file
    }

    let id: String
    let kind: Kind
    let fileName: String
    let storedFileName: String
    let fileSize: Int64
    let pixelWidth: Int?
    let pixelHeight: Int?
    let mediaType: String?

    var isImage: Bool { kind == .image }
    var isVideo: Bool { kind == .video }

    var dimensionText: String? {
        guard let w = pixelWidth, let h = pixelHeight, w > 0, h > 0 else { return nil }
        return "\(w)×\(h)"
    }
}

struct SharedInboxBatch: Codable, Sendable, Identifiable, Equatable {
    static let currentVersion = 1

    let version: Int
    let id: String
    let createdAt: TimeInterval
    var items: [SharedInboxItem]
    var sharedText: String?
    var truncatedCount: Int

    init(
        id: String = UUID().uuidString.lowercased(),
        createdAt: TimeInterval = Date().timeIntervalSince1970,
        items: [SharedInboxItem],
        sharedText: String? = nil,
        truncatedCount: Int = 0
    ) {
        self.version = Self.currentVersion
        self.id = id
        self.createdAt = createdAt
        self.items = items
        self.sharedText = sharedText
        self.truncatedCount = truncatedCount
    }

    var hasContent: Bool {
        !items.isEmpty || !(sharedText?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true)
    }

    var imageCount: Int {
        items.filter(\.isImage).count
    }

    var allImages: Bool {
        !items.isEmpty && items.allSatisfy(\.isImage)
    }
}

enum LeverSharedInboxStore {
    static let appGroupID = "group.app.lever.mobile"
    static let maxItems = 8
    static let defaultMaxAge: TimeInterval = 24 * 3600
    static let urlScheme = "leverdevice"
    static let shareHost = "share"

    static let imageExtensions: Set<String> = [
        "png", "jpg", "jpeg", "webp", "gif", "heic", "heif", "bmp", "avif", "tiff", "tif",
    ]
    static let videoExtensions: Set<String> = [
        "avi", "m4v", "mkv", "mov", "mp4", "ogv", "webm",
    ]

    private static let manifestFileName = "manifest.json"
    private static let folderName = "SharedInbox"

    static func rootDirectory(override: URL? = nil) -> URL? {
        if let override { return override }
        return FileManager.default
            .containerURL(forSecurityApplicationGroupIdentifier: appGroupID)?
            .appendingPathComponent("Library/Caches/\(folderName)", isDirectory: true)
    }

    static func sanitizedBatchId(_ raw: String) -> String? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, trimmed.count <= 64 else { return nil }
        let allowed = CharacterSet(charactersIn: "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_")
        guard trimmed.unicodeScalars.allSatisfy({ allowed.contains($0) }) else { return nil }
        return trimmed
    }

    static func sanitizedStoredFileName(_ raw: String) -> String? {
        let name = (raw as NSString).lastPathComponent.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !name.isEmpty, name != ".", name != "..", !name.contains("/"), !name.contains("\\"), name != manifestFileName else {
            return nil
        }
        return name
    }

    static func sanitizedDisplayFileName(_ raw: String, fallbackBase: String, fallbackExt: String?) -> String {
        let baseComponent = (raw as NSString).lastPathComponent
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "\\", with: "_")
            .replacingOccurrences(of: "\0", with: "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        if !baseComponent.isEmpty, baseComponent != ".", baseComponent != ".." {
            if let ext = fallbackExt?.lowercased(), !ext.isEmpty, (baseComponent as NSString).pathExtension.isEmpty {
                return "\(baseComponent).\(ext)"
            }
            return baseComponent
        }
        if let ext = fallbackExt?.lowercased(), !ext.isEmpty {
            return "\(fallbackBase).\(ext)"
        }
        return fallbackBase
    }

    static func batchDirectory(id: String, overrideRoot: URL? = nil) -> URL? {
        guard let cleanId = sanitizedBatchId(id),
              let root = rootDirectory(override: overrideRoot) else {
            return nil
        }
        return root.appendingPathComponent(cleanId, isDirectory: true)
    }

    static func makeBatchDirectory(id: String, overrideRoot: URL? = nil) throws -> URL {
        guard let dir = batchDirectory(id: id, overrideRoot: overrideRoot) else {
            throw CocoaError(.fileNoSuchFile)
        }
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir
    }

    static func fileURL(batchId: String, storedFileName: String, overrideRoot: URL? = nil) -> URL? {
        guard let dir = batchDirectory(id: batchId, overrideRoot: overrideRoot),
              let cleanName = sanitizedStoredFileName(storedFileName) else {
            return nil
        }
        return dir.appendingPathComponent(cleanName, isDirectory: false)
    }

    static func saveBatch(_ batch: SharedInboxBatch, overrideRoot: URL? = nil) throws {
        let dir = try makeBatchDirectory(id: batch.id, overrideRoot: overrideRoot)
        let manifestURL = dir.appendingPathComponent(manifestFileName, isDirectory: false)
        let data = try JSONEncoder().encode(batch)
        #if os(iOS)
        let options: Data.WritingOptions = [.atomic, .completeFileProtectionUntilFirstUserAuthentication]
        #else
        let options: Data.WritingOptions = [.atomic]
        #endif
        try data.write(to: manifestURL, options: options)
    }

    static func loadBatch(id: String, overrideRoot: URL? = nil) -> SharedInboxBatch? {
        guard let dir = batchDirectory(id: id, overrideRoot: overrideRoot) else { return nil }
        let manifestURL = dir.appendingPathComponent(manifestFileName, isDirectory: false)
        guard let data = try? Data(contentsOf: manifestURL),
              var batch = try? JSONDecoder().decode(SharedInboxBatch.self, from: data),
              batch.version == SharedInboxBatch.currentVersion else {
            return nil
        }
        let fm = FileManager.default
        batch.items = batch.items.filter { item in
            guard let url = fileURL(batchId: batch.id, storedFileName: item.storedFileName, overrideRoot: overrideRoot) else {
                return false
            }
            return fm.fileExists(atPath: url.path)
        }
        guard batch.hasContent else { return nil }
        return batch
    }

    @discardableResult
    static func removeItem(batchId: String, itemId: String, overrideRoot: URL? = nil) -> SharedInboxBatch? {
        guard var batch = loadBatch(id: batchId, overrideRoot: overrideRoot) else { return nil }
        guard let idx = batch.items.firstIndex(where: { $0.id == itemId }) else { return batch }
        let removed = batch.items.remove(at: idx)
        if let fileURL = fileURL(batchId: batchId, storedFileName: removed.storedFileName, overrideRoot: overrideRoot) {
            try? FileManager.default.removeItem(at: fileURL)
        }
        if !batch.hasContent {
            deleteBatch(id: batchId, overrideRoot: overrideRoot)
            return nil
        }
        try? saveBatch(batch, overrideRoot: overrideRoot)
        return batch
    }

    static func deleteBatch(id: String, overrideRoot: URL? = nil) {
        guard let dir = batchDirectory(id: id, overrideRoot: overrideRoot) else { return }
        try? FileManager.default.removeItem(at: dir)
    }

    static func pruneExpiredBatches(
        excluding activeIds: Set<String> = [],
        maxAge: TimeInterval = defaultMaxAge,
        overrideRoot: URL? = nil
    ) {
        guard let root = rootDirectory(override: overrideRoot) else { return }
        let fm = FileManager.default
        guard let entries = try? fm.contentsOfDirectory(
            at: root,
            includingPropertiesForKeys: [.contentModificationDateKey, .isDirectoryKey],
            options: [.skipsHiddenFiles]
        ) else {
            return
        }
        let now = Date().timeIntervalSince1970
        for url in entries {
            let name = url.lastPathComponent
            if activeIds.contains(name) { continue }
            let manifestURL = url.appendingPathComponent(manifestFileName, isDirectory: false)
            if let data = try? Data(contentsOf: manifestURL),
               let batch = try? JSONDecoder().decode(SharedInboxBatch.self, from: data) {
                if now - batch.createdAt > maxAge {
                    try? fm.removeItem(at: url)
                }
            } else {
                let mtime = (try? url.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate)?.timeIntervalSince1970 ?? 0
                if now - mtime > max(600, maxAge) {
                    try? fm.removeItem(at: url)
                }
            }
        }
    }

    static func shareHandoffURL(batchId: String) -> URL? {
        guard let cleanId = sanitizedBatchId(batchId) else { return nil }
        var comps = URLComponents()
        comps.scheme = urlScheme
        comps.host = shareHost
        comps.queryItems = [URLQueryItem(name: "batch", value: cleanId)]
        return comps.url
    }

    static func parseBatchId(from url: URL) -> String? {
        guard url.scheme == urlScheme,
              url.host == shareHost,
              let comps = URLComponents(url: url, resolvingAgainstBaseURL: false),
              let raw = comps.queryItems?.first(where: { $0.name == "batch" })?.value else {
            return nil
        }
        return sanitizedBatchId(raw)
    }

    static func formattedByteSize(_ bytes: Int64) -> String {
        guard bytes > 0 else { return "" }
        let kb = Double(bytes) / 1024.0
        if kb < 1024.0 {
            return "\(max(1, Int(kb.rounded()))) KB"
        }
        let mb = kb / 1024.0
        if mb < 10.0 {
            return String(format: "%.1f MB", mb)
        }
        return "\(Int(mb.rounded())) MB"
    }
}
