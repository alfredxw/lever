import Foundation
import LeverCore
import UIKit

enum LeverCoreError: LocalizedError {
    case message(String)
    case http(Int, String)
    case invalidResponse

    var errorDescription: String? {
        switch self {
        case .http(_, let msg), .message(let msg): return msg
        case .invalidResponse: return L("无效的内部响应格式", "Invalid internal response format")
        }
    }
}

struct CoreEvent: Sendable {
    let kind: String
    let payloadData: Data

    var payload: String {
        guard !payloadData.isEmpty else { return "" }
        return String(data: payloadData, encoding: .utf8) ?? ""
    }
}

private struct Envelope<T: Decodable>: Decodable {
    let ok: Bool
    let data: T?
    let source: String?
    let error: String?
    let status: Int?

    enum CodingKeys: String, CodingKey {
        case ok, data, source, error, status
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        ok = try c.decode(Bool.self, forKey: .ok)
        source = try c.decodeIfPresent(String.self, forKey: .source)
        error = try c.decodeIfPresent(String.self, forKey: .error)
        status = try c.decodeIfPresent(Int.self, forKey: .status)
        if ok, source != "dropbox", c.contains(.data) {
            if try c.decodeNil(forKey: .data) {
                data = JSONValue.null as? T
            } else {
                data = try c.decode(T.self, forKey: .data)
            }
        } else {
            data = nil
        }
    }
}

enum CoreWriteResult<T> {
    case committed(T)
    case queuedInDropbox
}

private struct NativeOfflineRequestPayload: Encodable {
    let method: String
    let path: String
    let body: String
    let allowDropbox: Bool
    let dropboxId: String?
    let replaceSlot: String?
}

private struct RawEnvelope: Decodable {
    let ok: Bool
    let source: String?
    let error: String?
    let status: Int?
}

/// Async Swift bridge around LeverCore.xcframework (Go transport, signing, LAN/Hub routing).
///
/// Blocking Go CGO calls run on a dedicated I/O DispatchQueue instead of Swift's
/// cooperative thread pool, and support immediate Go context cancellation when
/// their enclosing Swift Task is cancelled.
final class LeverBridge: @unchecked Sendable {
    static let shared = LeverBridge()

    private let lock = NSLock()
    private let ioQueue = DispatchQueue(label: "lever.core.io", qos: .userInitiated, attributes: .concurrent)
    private let lifecycleQueue = DispatchQueue(label: "lever.core.lifecycle", qos: .userInitiated)
    private struct Subscriber {
        let id: UUID
        let kinds: Set<String>?
        let continuation: AsyncStream<CoreEvent>.Continuation
    }

    private var subscribers: [Subscriber] = []
    private var initialized = false
    private var credentialRevision = 0
    private var nextRequestID: UInt64 = 1
    private var watchGeneration: UInt64 = 0
    private var chatWatchGeneration: UInt64 = 0

    func invalidateRequests() { lock.withLock { credentialRevision &+= 1 } }

    private init() {}

    func start() {
        lock.lock()
        let already = initialized
        initialized = true
        lock.unlock()
        guard !already else { return }

        let getFn: lever_secret_get_fn = { keyPtr, outValPtr in
            outValPtr?.pointee = nil
            guard let keyPtr else { return LEVER_SECRET_TRANSIENT_ERR }
            let key = String(cString: keyPtr)
            switch KeychainStore.shared.read(key) {
            case .found(let value):
                guard let dup = strdup(value) else { return LEVER_SECRET_TRANSIENT_ERR }
                outValPtr?.pointee = dup
                return LEVER_SECRET_OK
            case .notFound:
                return LEVER_SECRET_NOT_FOUND
            case .unavailable:
                return LEVER_SECRET_TRANSIENT_ERR
            }
        }
        let setFn: lever_secret_set_fn = { keyPtr, valPtr in
            guard let keyPtr, let valPtr else { return -1 }
            let ok = KeychainStore.shared.set(String(cString: keyPtr), value: String(cString: valPtr))
            return ok ? 0 : -1
        }
        let delFn: lever_secret_del_fn = { keyPtr in
            guard let keyPtr else { return -1 }
            return KeychainStore.shared.delete(String(cString: keyPtr)) ? 0 : -1
        }
        let eventFn: lever_event_fn = { kindPtr, payloadPtr in
            let kind = kindPtr.map { String(cString: $0) } ?? ""
            let payloadData: Data
            if let payloadPtr {
                let len = strlen(payloadPtr)
                payloadData = len > 0 ? Data(bytes: payloadPtr, count: len) : Data()
            } else {
                payloadData = Data()
            }
            LeverBridge.shared.broadcast(CoreEvent(kind: kind, payloadData: payloadData))
        }
        let freeFn: lever_free_fn = { ptr in
            if let ptr { free(ptr) }
        }

        LeverCore_Init(getFn, setFn, delFn, eventFn, freeFn)
        setPlatform(name: "iPhone")
        DispatchQueue.main.async {
            let devName = UIDevice.current.name.trimmingCharacters(in: .whitespacesAndNewlines)
            if !devName.isEmpty {
                LeverBridge.shared.setPlatform(name: devName)
            }
        }
    }

    func setPlatform(name: String) {
        withMutableCString("ios") { cPlat in
            withMutableCString(name) { cName in
                LeverCore_SetPlatform(cPlat, cName)
            }
        }
    }

    func events(
        kinds: Set<String>? = nil,
        bufferingPolicy: AsyncStream<CoreEvent>.Continuation.BufferingPolicy = .unbounded
    ) -> AsyncStream<CoreEvent> {
        let id = UUID()
        return AsyncStream(bufferingPolicy: bufferingPolicy) { continuation in
            lock.lock()
            subscribers.append(Subscriber(id: id, kinds: kinds, continuation: continuation))
            lock.unlock()
            continuation.onTermination = { [weak self] _ in
                self?.removeContinuation(id)
            }
        }
    }

    private func removeContinuation(_ id: UUID) {
        lock.lock()
        subscribers.removeAll { $0.id == id }
        lock.unlock()
    }

    private func broadcast(_ event: CoreEvent) {
        lock.lock()
        let active = subscribers
        lock.unlock()
        for sub in active {
            if let kinds = sub.kinds, !kinds.contains(event.kind) {
                continue
            }
            sub.continuation.yield(event)
        }
    }

    func isValidPairLink(_ link: String) -> Bool {
        withMutableCString(link) { cLink in
            LeverCore_ValidPairLink(cLink) == 1
        }
    }

    func status() async throws -> CoreStatus {
        try await runBlocking { _ in
            let ptr = LeverCore_Status()
            return try self.decodeEnvelope(ptr, as: CoreStatus.self).value
        }
    }

    func pair(link: String, deviceName: String) async throws {
        try await runBlocking { _ in
            let ptr = self.withMutableCString(link) { cLink in
                self.withMutableCString(deviceName) { cName in
                    LeverCore_Pair(cLink, cName)
                }
            }
            _ = try self.decodeEnvelope(ptr, as: Bool.self)
        }
    }

    func unpair() async throws {
        try await runBlocking { _ in
            let ptr = LeverCore_Unpair()
            _ = try self.decodeEnvelope(ptr, as: Bool.self)
        }
    }

    func request<T: Decodable>(_ method: String, path: String, body: Encodable? = nil, as type: T.Type = T.self) async throws -> T {
        try await requestWithSource(method, path: path, body: body, as: type).value
    }

    func requestWithSource<T: Decodable>(_ method: String, path: String, body: Encodable? = nil, as type: T.Type = T.self) async throws -> (value: T, fromCache: Bool) {
        let bodyString: String
        if let body {
            let data = try JSONEncoder().encode(AnyEncodable(body))
            bodyString = String(data: data, encoding: .utf8) ?? ""
        } else {
            bodyString = ""
        }
        return try await runBlocking(cancellable: true) { reqID in
            let ptr = self.withMutableCString(method) { cMethod in
                self.withMutableCString(path) { cPath in
                    self.withMutableCString(bodyString) { cBody in
                        LeverCore_Request(reqID, cMethod, cPath, cBody)
                    }
                }
            }
            return try self.decodeEnvelope(ptr, as: T.self)
        }
    }

    func requestWrite<T: Decodable>(
        _ method: String,
        path: String,
        body: Encodable? = nil,
        allowDropbox: Bool = false,
        dropboxId: String? = nil,
        replaceSlot: String? = nil,
        as type: T.Type = T.self
    ) async throws -> CoreWriteResult<T> {
        let bodyString: String
        if let body {
            let data = try JSONEncoder().encode(AnyEncodable(body))
            bodyString = String(data: data, encoding: .utf8) ?? ""
        } else {
            bodyString = ""
        }
        if allowDropbox {
            let payload = NativeOfflineRequestPayload(
                method: method,
                path: path,
                body: bodyString,
                allowDropbox: true,
                dropboxId: dropboxId,
                replaceSlot: replaceSlot
            )
            let payloadData = try JSONEncoder().encode(payload)
            let payloadString = String(data: payloadData, encoding: .utf8) ?? ""
            return try await runBlocking(cancellable: true) { reqID in
                let ptr = self.withMutableCString("POST") { cMethod in
                    self.withMutableCString("/native/offline-request") { cPath in
                        self.withMutableCString(payloadString) { cBody in
                            LeverCore_Request(reqID, cMethod, cPath, cBody)
                        }
                    }
                }
                return try self.decodeWriteEnvelope(ptr, as: T.self)
            }
        }
        return try await runBlocking(cancellable: true) { reqID in
            let ptr = self.withMutableCString(method) { cMethod in
                self.withMutableCString(path) { cPath in
                    self.withMutableCString(bodyString) { cBody in
                        LeverCore_Request(reqID, cMethod, cPath, cBody)
                    }
                }
            }
            return try self.decodeWriteEnvelope(ptr, as: T.self)
        }
    }

    func fetchBinary(_ path: String) async throws -> Data {
        try await fetchBinaryWithContentType(path).data
    }

    func fetchBinaryWithContentType(_ path: String) async throws -> (data: Data, contentType: String) {
        try await runBlocking(cancellable: true) { reqID in
            guard let pointer = self.withMutableCString(path, { LeverCore_FetchBinary(reqID, $0) }) else {
                throw LeverCoreError.invalidResponse
            }
            let result = pointer.pointee
            defer { LeverCore_FreeBinary(pointer) }
            if let error = result.error { throw LeverCoreError.http(Int(result.status), String(cString: error)) }
            let contentType = result.content_type.map { String(cString: $0) } ?? ""
            guard result.length > 0 else { return (Data(), contentType) }
            guard let bytes = result.data else { throw LeverCoreError.invalidResponse }
            return (Data(bytes: bytes, count: Int(result.length)), contentType)
        }
    }

    func uploadAttachmentFile(
        transferId: String,
        deviceId: String,
        chatId: String,
        agentId: String,
        fileName: String,
        filePath: String
    ) async throws -> AttachmentRef {
        let req = NativeAttachmentUploadRequest(
            transferId: transferId,
            deviceId: deviceId,
            chatId: chatId,
            agentId: agentId,
            name: fileName,
            path: filePath
        )
        return try await request("POST", path: "/native/attachments/upload", body: req)
    }

    func downloadAttachmentFile(
        transferId: String,
        deviceId: String,
        attachmentId: String,
        destPath: String
    ) async throws -> DownloadedFileResult {
        let req = NativeAttachmentDownloadRequest(
            transferId: transferId,
            deviceId: deviceId,
            attachmentId: attachmentId,
            destPath: destPath
        )
        return try await request("POST", path: "/native/attachments/download", body: req)
    }

    func requestVoid(_ method: String, path: String, body: Encodable? = nil) async throws {
        let bodyString: String
        if let body {
            let data = try JSONEncoder().encode(AnyEncodable(body))
            bodyString = String(data: data, encoding: .utf8) ?? ""
        } else {
            bodyString = ""
        }
        try await runBlocking(cancellable: true) { reqID in
            let ptr = self.withMutableCString(method) { cMethod in
                self.withMutableCString(path) { cPath in
                    self.withMutableCString(bodyString) { cBody in
                        LeverCore_Request(reqID, cMethod, cPath, cBody)
                    }
                }
            }
            try self.validateEnvelope(ptr)
        }
    }

    /// Serialized watch toggle with monotonic generation so a delayed background
    /// `watch(false)` can never tear down a newer foreground `watch(true)`.
    func watch(_ active: Bool) async {
        let gen: UInt64 = lock.withLock {
            watchGeneration &+= 1
            return watchGeneration
        }
        await runLifecycle {
            let ptr = LeverCore_Watch(active ? 1 : 0, gen)
            _ = try? self.validateEnvelope(ptr)
        }
    }

    func nextChatWatchGeneration() -> UInt64 {
        lock.withLock {
            chatWatchGeneration &+= 1
            return chatWatchGeneration
        }
    }

    func watchChat(nodeId: String, chatId: String, after: String = "latest", generation: UInt64? = nil) async {
        let gen: UInt64 = generation ?? nextChatWatchGeneration()
        await runLifecycle {
            let current = self.lock.withLock { self.chatWatchGeneration }
            guard gen == current else { return }
            self.withMutableCString(nodeId) { cNode in
                self.withMutableCString(chatId) { cChat in
                    self.withMutableCString(after) { cAfter in
                        LeverCore_WatchChat(cNode, cChat, cAfter)
                    }
                }
            }
        }
    }

    func stopWatchChat(generation: UInt64? = nil) async {
        await watchChat(nodeId: "", chatId: "", after: "", generation: generation)
    }

    func setLANAvailable(_ available: Bool) {
        // Non-blocking mutex toggle in Go; call synchronously so cold-start
        // cellular/Wi-Fi state is visible before the first /devices probe.
        LeverCore_SetLANAvailable(available ? 1 : 0)
    }

    func networkChanged() async {
        await runLifecycle {
            LeverCore_NetworkChanged()
        }
    }

    func prepareReconnect(forceRestart: Bool = false) async {
        await runLifecycle {
            LeverCore_PrepareReconnect(forceRestart ? 1 : 0)
        }
    }

    func clearSecretCache() async {
        await runLifecycle {
            LeverCore_ClearSecretCache()
        }
    }

    func registerPushToken(_ token: String, environment: String? = LeverAPNsEnvironment.current) async throws {
        var body: [String: String] = ["token": token]
        if let env = environment, !env.isEmpty {
            body["environment"] = env
        }
        try await requestVoid("PUT", path: "/native/push", body: body)
    }

    func disablePush() async throws {
        try await runBlocking { _ in
            let ptr = LeverCore_DisablePush()
            _ = try self.decodeEnvelope(ptr, as: Bool.self)
        }
    }

    func openPush(payload: String) async throws -> PushNotice {
        try await runBlocking { _ in
            let ptr = self.withMutableCString(payload) { cPayload in
                LeverCore_OpenPush(cPayload)
            }
            return try self.decodeEnvelope(ptr, as: PushNotice.self).value
        }
    }

    private func runLifecycle(_ work: @escaping @Sendable () -> Void) async {
        await withCheckedContinuation { continuation in
            lifecycleQueue.async {
                work()
                continuation.resume()
            }
        }
    }

    private func runBlocking<T: Sendable>(
        cancellable: Bool = false,
        _ work: @escaping @Sendable (UInt64) throws -> T
    ) async throws -> T {
        let (revision, reqID): (Int, UInt64) = lock.withLock {
            let id: UInt64
            if cancellable {
                id = nextRequestID
                nextRequestID &+= 1
                if nextRequestID == 0 { nextRequestID = 1 }
            } else {
                id = 0
            }
            return (credentialRevision, id)
        }
        try Task.checkCancellation()
        let value: T = try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                ioQueue.async {
                    do {
                        let result = try work(reqID)
                        continuation.resume(returning: result)
                    } catch {
                        continuation.resume(throwing: error)
                    }
                }
            }
        } onCancel: {
            if reqID != 0 {
                LeverCore_CancelRequest(reqID)
            }
        }
        try Task.checkCancellation()
        guard lock.withLock({ revision == credentialRevision }) else { throw CancellationError() }
        return value
    }

    private func withMutableCString<R>(_ string: String, _ body: (UnsafeMutablePointer<CChar>?) -> R) -> R {
        guard let dup = strdup(string) else { return body(nil) }
        defer { free(dup) }
        return body(dup)
    }

    private func decodeEnvelope<T: Decodable>(_ ptr: UnsafeMutablePointer<CChar>?, as type: T.Type) throws -> (value: T, fromCache: Bool) {
        guard let ptr else { throw LeverCoreError.invalidResponse }
        defer { LeverCore_Free(ptr) }
        let len = strlen(ptr)
        let data = Data(bytesNoCopy: ptr, count: len, deallocator: .none)
        let env = try JSONDecoder().decode(Envelope<T>.self, from: data)
        if !env.ok {
            if let status = env.status { throw LeverCoreError.http(status, env.error ?? L("操作失败", "Operation failed")) }
            throw LeverCoreError.message(env.error ?? L("操作失败", "Operation failed"))
        }
        if env.source == "dropbox" {
            // Never decode synthetic {"queued":true,"via":"dropbox"} into an expected domain entity.
            throw LeverCoreError.http(503, L("远端主机离线", "Remote host is offline"))
        }
        guard let value = env.data else {
            throw LeverCoreError.invalidResponse
        }
        return (value, env.source == "cache")
    }

    private func decodeWriteEnvelope<T: Decodable>(_ ptr: UnsafeMutablePointer<CChar>?, as type: T.Type) throws -> CoreWriteResult<T> {
        guard let ptr else { throw LeverCoreError.invalidResponse }
        defer { LeverCore_Free(ptr) }
        let len = strlen(ptr)
        let data = Data(bytesNoCopy: ptr, count: len, deallocator: .none)
        let env = try JSONDecoder().decode(Envelope<T>.self, from: data)
        if !env.ok {
            if let status = env.status { throw LeverCoreError.http(status, env.error ?? L("操作失败", "Operation failed")) }
            throw LeverCoreError.message(env.error ?? L("操作失败", "Operation failed"))
        }
        if env.source == "dropbox" {
            return .queuedInDropbox
        }
        guard let value = env.data else {
            throw LeverCoreError.invalidResponse
        }
        return .committed(value)
    }

    private func validateEnvelope(_ ptr: UnsafeMutablePointer<CChar>?) throws {
        guard let ptr else { throw LeverCoreError.invalidResponse }
        defer { LeverCore_Free(ptr) }
        let len = strlen(ptr)
        let data = Data(bytesNoCopy: ptr, count: len, deallocator: .none)
        let env = try JSONDecoder().decode(RawEnvelope.self, from: data)
        if !env.ok {
            if let status = env.status { throw LeverCoreError.http(status, env.error ?? L("操作失败", "Operation failed")) }
            throw LeverCoreError.message(env.error ?? L("操作失败", "Operation failed"))
        }
    }
}

private struct AnyEncodable: Encodable {
    private let encodeImpl: (Encoder) throws -> Void

    init(_ wrapped: Encodable) {
        self.encodeImpl = wrapped.encode
    }

    func encode(to encoder: Encoder) throws {
        try encodeImpl(encoder)
    }
}

enum LeverAPNsEnvironment {
    /// Detects the active APNs environment ("development" or "production") from the signed app bundle's
    /// embedded provisioning profile. Avoids `#if DEBUG` because `make mobile-ios-install` builds with
    /// the Release configuration while signing with a debugging profile (`aps-environment = development`).
    static let current: String? = detect()

    static func detect(bundle: Bundle = .main) -> String? {
        #if targetEnvironment(simulator)
        return "development"
        #else
        guard let url = bundle.url(forResource: "embedded", withExtension: "mobileprovision") else {
            return "production"
        }
        guard let data = try? Data(contentsOf: url),
              let startRange = data.range(of: Data("<plist".utf8)),
              let endRange = data.range(of: Data("</plist>".utf8), in: startRange.lowerBound..<data.endIndex)
        else {
            return nil
        }
        let plistData = data[startRange.lowerBound..<endRange.upperBound]
        guard let plist = try? PropertyListSerialization.propertyList(from: plistData, options: [], format: nil) as? [String: Any],
              let entitlements = plist["Entitlements"] as? [String: Any],
              let env = entitlements["aps-environment"] as? String
        else {
            return nil
        }
        switch env.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "development":
            return "development"
        case "production":
            return "production"
        default:
            return nil
        }
        #endif
    }
}
