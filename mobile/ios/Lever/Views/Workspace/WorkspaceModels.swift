import Foundation

// MARK: - Remote Peer Workspace Wire Contracts

struct WorkspaceFileEntry: Codable, Sendable, Equatable, Hashable, Identifiable {
    let name: String
    let path: String
    let directory: Bool
    let size: Int64
    let gitIgnored: Bool?

    var id: String { path }
    var isIgnored: Bool { gitIgnored == true }
}

struct WorkspaceFileContent: Codable, Sendable, Equatable {
    let path: String
    let content: String
    let truncated: Bool
    let version: String
}

struct WorkspaceFileWriteRequest: Encodable {
    let content: String
    let version: String
    let rootPath: String
}

struct WorkspaceCreateRequest: Encodable {
    let rootPath: String
    let directory: Bool
}

struct WorkspaceFileOperationRequest: Encodable {
    let rootPath: String
    let operation: String // "rename" | "delete"
    let destination: String?
}

struct WorkspaceFileMatch: Codable, Sendable, Equatable, Hashable, Identifiable {
    let rootId: String
    let path: String
    let line: Int
    let column: Int
    let endColumn: Int
    let text: String

    var id: String { "\(rootId):\(path):\(line):\(column)" }
}

struct WorkspaceFileSearch: Codable, Sendable, Equatable {
    let matches: [WorkspaceFileMatch]?
    let truncated: Bool?
    let truncatedReason: String?
    let cappedFiles: [String: Bool]?
}

struct WorkspaceGitSummary: Codable, Sendable, Equatable, Identifiable {
    let root: WorkspaceRoot
    let branch: String?
    let head: String?
    let upstream: String?
    let ahead: Int?
    let behind: Int?
    let files: Int
    let additions: Int
    let deletions: Int
    let truncated: Bool?
    let error: String?

    var id: String { root.id }
}

struct WorkspaceDiffFile: Codable, Sendable, Equatable, Hashable, Identifiable {
    let path: String
    let status: String
    let additions: Int
    let deletions: Int
    let binary: Bool?

    var id: String { path }
}

struct RemoteDesktopStatus: Decodable, Sendable {
    let mode: String
    let os: String
    let online: Bool
    let busy: Bool
    let locked: Bool
    let capture: Bool
    let system: Bool
    let systemReady: Bool
    let systemPort: Int?
    let resumeDesktop: Bool?

    var canSignIn: Bool {
        mode == "control" && online && !busy && system && systemReady
    }

    var canOpen: Bool {
        let canView = (mode == "view" || mode == "control") && online && !busy && !locked && capture
        return canView || canSignIn
    }
}

struct RemoteBrowserTabInfo: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let title: String
    let url: String
    let active: Bool
}

struct RemoteBrowserSessionSummary: Decodable, Sendable, Equatable, Identifiable {
    let sessionId: String?
    let sessionName: String
    let backend: String
    let title: String?
    let url: String?
    let tabCount: Int?
    let active: Bool?

    var id: String { sessionName }
}

struct RemoteBrowserStatus: Decodable, Sendable, Equatable {
    let enabled: Bool
    let mode: String
    let ready: Bool
    let connected: Bool
    let hasToken: Bool?
    let os: String
    let sessionId: String?
    let sessionName: String?
    let reasonCode: String?
    let note: String?
    let recovery: [String]?
    let sessions: [RemoteBrowserSessionSummary]?

    var canOpen: Bool {
        enabled && (mode == "extension" || mode == "standalone" || mode == "ego-lite")
    }
}

struct MobilePortForwardInfo: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let nodeId: String
    var system: Bool? = nil
    let remotePort: Int
    let localPort: Int
    let url: String
}

private struct MobilePortForwardStartRequest: Encodable {
    let node: String
    let port: Int
}

struct WorkspaceDiffResult: Codable, Sendable, Equatable {
    let repository: String?
    let patch: String
    let untracked: [String]?
    let files: [WorkspaceDiffFile]?
    let singleFile: Bool?
}

struct WorkspaceGitCommit: Codable, Sendable, Equatable, Hashable, Identifiable {
    let hash: String
    let subject: String
    let committedAt: String?

    var id: String { hash }
    var shortHash: String { String(hash.prefix(7)) }
}

enum InitialWorkspaceDestination: Hashable, Identifiable {
    case file(root: WorkspaceRoot, path: String, highlightLine: Int?, preferHTMLPreview: Bool)
    case directory(root: WorkspaceRoot, path: String)
    case hostFile(path: String, highlightLine: Int?, preferHTMLPreview: Bool)
    case hostDirectory(path: String)

    var id: String {
        switch self {
        case .file(let root, let path, let line, let html):
            return "file:\(root.id):\(path):\(line ?? 0):\(html)"
        case .directory(let root, let path):
            return "dir:\(root.id):\(path)"
        case .hostFile(let path, let line, let html):
            return "host-file:\(path):\(line ?? 0):\(html)"
        case .hostDirectory(let path):
            return "host-dir:\(path)"
        }
    }
}

extension DeviceInfo {
    var supportsRemoteDesktop: Bool {
        !revoked && node?.accessLevel == "admin" && node?.features.contains("desktop_v1") == true
    }

    var supportsRemoteBrowser: Bool {
        !revoked && node?.accessLevel == "admin" && node?.readOnlyFs != true && node?.features.contains("browser_v1") == true
    }

    var supportsHostFiles: Bool {
        node?.features.contains("host_files_v1") == true
    }
}

// MARK: - Peer Workspace API Helpers

enum WorkspaceAPI {
    static func agentPath(
        device: String,
        agent: String,
        resource: String,
        query: [(String, String)] = [],
        sessionId: String? = nil
    ) -> String {
        var comps = URLComponents()
        comps.path = "/api/nodes/\(device)/agents/\(agent)/\(resource)"
        var items = query.map { URLQueryItem(name: $0.0, value: $0.1) }
        if let sid = sessionId, !sid.isEmpty, !query.contains(where: { $0.0 == "sessionId" }) {
            items.append(URLQueryItem(name: "sessionId", value: sid))
        }
        if !items.isEmpty {
            comps.queryItems = items
        }
        return comps.string ?? "/api/nodes/\(device)/agents/\(agent)/\(resource)"
    }

    static func rawFileBinaryPath(device: String, agent: String, rootId: String, path: String, sessionId: String? = nil) -> String {
        agentPath(
            device: device,
            agent: agent,
            resource: "file",
            query: [("root", rootId), ("path", path), ("raw", "true")],
            sessionId: sessionId
        )
    }

    static func hostFilePath(device: String, path: String) -> String {
        var comps = URLComponents()
        comps.path = "/api/nodes/\(device)/host-file"
        comps.queryItems = [URLQueryItem(name: "path", value: path)]
        return comps.string ?? "/api/nodes/\(device)/host-file"
    }

    static func hostFilesPath(device: String, path: String) -> String {
        var comps = URLComponents()
        comps.path = "/api/nodes/\(device)/host-files"
        comps.queryItems = [URLQueryItem(name: "path", value: path)]
        return comps.string ?? "/api/nodes/\(device)/host-files"
    }

    static func rawHostFileBinaryPath(device: String, path: String) -> String {
        var comps = URLComponents()
        comps.path = "/api/nodes/\(device)/host-file"
        comps.queryItems = [
            URLQueryItem(name: "path", value: path),
            URLQueryItem(name: "raw", value: "true"),
        ]
        return comps.string ?? ""
    }

    static func runPreviewBinaryPath(device: String, runId: String, kind: String, path: String) -> String {
        var comps = URLComponents()
        comps.path = "/api/nodes/\(device)/runs/\(runId)/preview"
        comps.queryItems = [
            URLQueryItem(name: "kind", value: kind),
            URLQueryItem(name: "path", value: path),
        ]
        return comps.string ?? ""
    }

    static func fetchRoots(device: String, agent: String) async throws -> (roots: [WorkspaceRoot], primaryRootId: String?) {
        let index: PeerIndex = try await LeverBridge.shared.request(
            "GET",
            path: "/api/nodes/\(device)/overview"
        )
        let match = index.agents?.first(where: { $0.id == agent })
        return (match?.profile.roots ?? [], match?.profile.primaryRootId)
    }

    static func desktopStatus(device: String) async throws -> RemoteDesktopStatus {
        try await LeverBridge.shared.request("GET", path: "/api/nodes/\(device)/remote-desktop")
    }

    static func browserStatus(device: String, sessionId: String?) async throws -> RemoteBrowserStatus {
        var path = "/api/nodes/\(device)/browser/status"
        if let sessionId, !sessionId.isEmpty,
           let encoded = sessionId.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) {
            path += "?sessionId=\(encoded)"
        }
        return try await LeverBridge.shared.request("GET", path: path)
    }

    static func ensureBrowserSession(device: String, sessionId: String?) async throws -> RemoteBrowserStatus {
        struct EnsureBody: Encodable { let sessionId: String }
        return try await LeverBridge.shared.request(
            "POST",
            path: "/api/nodes/\(device)/browser/sessions/ensure",
            body: EnsureBody(sessionId: sessionId ?? "")
        )
    }

    static func openChrome(device: String) async throws {
        struct EmptyBody: Encodable {}
        try await LeverBridge.shared.requestVoid(
            "POST",
            path: "/api/nodes/\(device)/automation/open-chrome",
            body: EmptyBody()
        )
    }

    static func listPortForwards() async throws -> [MobilePortForwardInfo] {
        try await LeverBridge.shared.request("GET", path: "/native/ports/forward")
    }

    static func startSystemForward(device: String, port: Int) async throws -> MobilePortForwardInfo {
        try await LeverBridge.shared.request(
            "POST",
            path: "/native/remote-desktop/forward",
            body: MobilePortForwardStartRequest(node: device, port: port)
        )
    }

    static func stopPortForward(id: String) async throws {
        try await LeverBridge.shared.requestVoid("DELETE", path: "/native/ports/forward/\(id)")
    }
}

// MARK: - File Kind, Syntax Language & Icons

enum WorkspaceFileKind: Equatable {
    case text
    case markdown
    case html
    case svg
    case image
    case quickLook

    static func classify(path: String) -> WorkspaceFileKind {
        let ext = (path as NSString).pathExtension.lowercased()
        switch ext {
        case "md", "markdown", "mdx":
            return .markdown
        case "html", "htm":
            return .html
        case "svg":
            return .svg
        case "png", "jpg", "jpeg", "gif", "webp", "heic", "heif", "bmp", "ico", "tiff", "tif":
            return .image
        case "pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx",
             "pages", "numbers", "key", "rtf", "mp3", "wav", "m4a",
             "mp4", "mov", "m4v", "zip", "tar", "gz", "dmg", "ipa", "apk":
            return .quickLook
        default:
            return .text
        }
    }

    static func syntaxLanguage(for path: String) -> String {
        let fileName = ((path as NSString).lastPathComponent).lowercased()
        switch fileName {
        case "dockerfile": return "docker"
        case "makefile", "gnumakefile": return "makefile"
        case "podfile", "gemfile", "rakefile": return "ruby"
        case ".gitignore", ".dockerignore", ".env", ".env.example": return "bash"
        default: break
        }
        let ext = (path as NSString).pathExtension.lowercased()
        switch ext {
        case "swift": return "swift"
        case "go": return "go"
        case "ts", "mts", "cts": return "typescript"
        case "tsx": return "tsx"
        case "js", "mjs", "cjs": return "javascript"
        case "jsx": return "jsx"
        case "py", "pyi": return "python"
        case "rs": return "rust"
        case "rb": return "ruby"
        case "java": return "java"
        case "kt", "kts": return "kotlin"
        case "c", "h": return "c"
        case "cc", "cpp", "cxx", "hpp", "hh", "mm": return "cpp"
        case "m": return "objectivec"
        case "cs": return "csharp"
        case "php": return "php"
        case "json", "jsonc", "jsonl": return "json"
        case "yaml", "yml": return "yaml"
        case "toml": return "toml"
        case "xml", "plist", "svg", "xcconfig": return "xml"
        case "html", "htm": return "markup"
        case "css": return "css"
        case "scss", "sass": return "scss"
        case "less": return "less"
        case "sql": return "sql"
        case "sh", "bash", "zsh", "fish": return "bash"
        case "md", "markdown", "mdx": return "markdown"
        case "diff", "patch": return "diff"
        case "proto": return "protobuf"
        case "graphql", "gql": return "graphql"
        case "lua": return "lua"
        case "r": return "r"
        case "dart": return "dart"
        case "zig": return "zig"
        default: return "text"
        }
    }

    static func sfSymbol(for entry: WorkspaceFileEntry) -> String {
        if entry.directory { return "folder.fill" }
        return sfSymbol(forPath: entry.path)
    }

    static func sfSymbol(forPath path: String) -> String {
        let ext = (path as NSString).pathExtension.lowercased()
        switch ext {
        case "swift", "go", "ts", "tsx", "js", "jsx", "py", "rs", "c", "cpp", "h", "hpp", "m", "mm", "java", "kt", "rb", "php", "cs", "dart", "zig":
            return "doc.plaintext"
        case "md", "markdown", "mdx", "txt", "rtf":
            return "doc.richtext"
        case "json", "yaml", "yml", "toml", "xml", "plist", "env", "ini", "conf":
            return "curlybraces"
        case "html", "htm", "css", "scss", "svg":
            return "globe"
        case "sh", "bash", "zsh":
            return "terminal"
        case "png", "jpg", "jpeg", "gif", "webp", "heic", "bmp", "ico":
            return "photo"
        case "pdf":
            return "doc.text.fill"
        case "mp3", "wav", "m4a":
            return "waveform"
        case "mp4", "mov", "m4v":
            return "film"
        case "zip", "tar", "gz", "tgz", "7z":
            return "doc.zipper"
        default:
            return "doc"
        }
    }
}
