import CryptoKit
import Darwin
import Foundation
import Security

/// Mirror of `internal/multinode.Accounts` stored in shared Keychain under `paired-controller-v1`.
struct StoredPushIdentity: Decodable, Sendable {
    let id: String
    let publicKey: Data?
}

struct StoredPushMembership: Decodable, Sendable {
    let hub: StoredPushIdentity
    let spaceId: String
    let deviceId: String
    let token: String
    let tlsPin: String?
}

struct StoredPushClientState: Decodable, Sendable {
    let directGrant: String?
    let origin: String?
    let direct: Bool?
    let membership: StoredPushMembership
    let key: Data?

    var isDirect: Bool {
        if direct == true { return true }
        return origin?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true
    }
}

private struct StoredPushAccounts: Decodable {
    let directGrant: String?
    let origin: String?
    let direct: Bool?
    let membership: StoredPushMembership
    let key: Data?
    let peers: [StoredPushClientState]?

    var primary: StoredPushClientState {
        StoredPushClientState(
            directGrant: directGrant,
            origin: origin,
            direct: direct,
            membership: membership,
            key: key
        )
    }
}

private struct StoredCloudPrefetchConfig: Decodable, Sendable {
    let enabled: Bool?
    let controlPlaneUrl: String?
    let accessToken: String?
    let registered: Bool?
    let endorsed: Bool?
    let relayTlsPin: String?

    var isUsable: Bool {
        enabled == true &&
        registered == true &&
        endorsed == true &&
        !(accessToken?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true) &&
        LeverHubSigner.normalizedOrigin(controlPlaneUrl ?? "https://api.lever.wang") != nil
    }
}

private struct StoredRelayPrefetchConfig: Decodable, Sendable {
    let enabled: Bool?
    let endpoint: String?
    let secret: String?
    let tlsPin: String?

    var isUsable: Bool {
        enabled == true &&
        !(secret?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true) &&
        LeverHubSigner.normalizedOrigin(endpoint ?? "") != nil
    }
}

struct VerifiedPushNotice: Sendable {
    let notice: DecryptedPushNotice
    let account: StoredPushClientState
}

/// Pure-Swift push notice decryption + pairing-scope validation matching `mobile/core.openPush`.
/// Shared by the main app and Notification Service Extension without linking `LeverCore`.
enum LeverPushAuth {
    static func openVerifiedNotice(payload: String) -> VerifiedPushNotice? {
        guard let prefJSON = LeverPushCrypto.readKeychainString(account: LeverPushCrypto.pushPrefAccount),
              let accountsJSON = LeverPushCrypto.readKeychainString(account: LeverPushCrypto.pairedAccountsAccount) else {
            return nil
        }
        return openVerifiedNotice(payload: payload, pushPrefJSON: prefJSON, accountsJSON: accountsJSON)
    }

    static func openVerifiedNotice(
        payload: String,
        pushPrefJSON: String,
        accountsJSON: String
    ) -> VerifiedPushNotice? {
        guard let prefData = pushPrefJSON.data(using: .utf8),
              let accountsData = accountsJSON.data(using: .utf8),
              let pref = try? JSONDecoder().decode(LeverPushCrypto.StoredPushPref.self, from: prefData),
              let accounts = try? JSONDecoder().decode(StoredPushAccounts.self, from: accountsData),
              let key = pref.key, key.count == 32,
              let prefDevice = pref.deviceId, !prefDevice.isEmpty,
              prefDevice == accounts.membership.deviceId,
              let notice = LeverPushCrypto.decryptNotice(payload: payload, key: key) else {
            return nil
        }

        let primary = accounts.primary
        if notice.hubId == primary.membership.hub.id && notice.spaceId == primary.membership.spaceId {
            return VerifiedPushNotice(notice: notice, account: primary)
        }
        for peer in accounts.peers ?? [] {
            if notice.hubId == peer.membership.hub.id && notice.spaceId == peer.membership.spaceId {
                return VerifiedPushNotice(notice: notice, account: peer)
            }
        }
        return nil
    }
}

/// Ed25519 request signing matching `internal/remoteproto.Sign`.
enum LeverHubSigner {
    private static let unreservedAllowed: CharacterSet = {
        var set = CharacterSet()
        set.insert(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~")
        return set
    }()

    static func normalizedOrigin(_ raw: String) -> String? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty,
              let components = URLComponents(string: trimmed),
              components.user == nil,
              components.password == nil,
              components.query == nil,
              components.fragment == nil,
              let scheme = components.scheme?.lowercased(),
              let host = components.host, !host.isEmpty else {
            return nil
        }
        let pathTrimmed = components.path.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        guard pathTrimmed.isEmpty else { return nil }
        guard scheme == "https" || (scheme == "http" && isLoopback(host)) else {
            return nil
        }
        let hostPart = host.contains(":") ? "[\(host)]" : host
        if let port = components.port {
            return "\(scheme)://\(hostPart):\(port)"
        }
        return "\(scheme)://\(hostPart)"
    }

    private static func isLoopback(_ host: String) -> Bool {
        let lower = host.lowercased()
        if lower == "localhost" || lower == "::1" || lower == "[::1]" {
            return true
        }
        var ipv4 = in_addr()
        if inet_pton(AF_INET, lower, &ipv4) == 1 {
            let value = UInt32(bigEndian: ipv4.s_addr)
            return (value & 0xFF00_0000) == 0x7F00_0000
        }
        var ipv6 = in6_addr()
        if inet_pton(AF_INET6, lower, &ipv6) == 1 {
            return withUnsafeBytes(of: ipv6) { raw in
                guard raw.count == 16 else { return false }
                for i in 0..<15 where raw[i] != 0 { return false }
                return raw[15] == 1
            }
        }
        return false
    }

    static func encodePathSegment(_ raw: String) -> String? {
        guard !raw.isEmpty, raw != ".", raw != ".." else { return nil }
        for scalar in raw.unicodeScalars {
            if scalar.value < 0x21 || scalar.value == 0x7F { return nil }
            if scalar == "/" || scalar == "\\" || scalar == "?" || scalar == "#" { return nil }
        }
        return raw.addingPercentEncoding(withAllowedCharacters: unreservedAllowed)
    }

    static func historyRequestURI(
        spaceId: String,
        deviceId: String,
        chatId: String,
        topicId: String?,
        limit: Int = 15
    ) -> String? {
        guard let space = encodePathSegment(spaceId),
              let device = encodePathSegment(deviceId) else {
            return nil
        }
        let clampedLimit = max(1, min(limit, 40))
        if let topicId, !topicId.isEmpty {
            guard let topic = encodePathSegment(topicId) else { return nil }
            return "/api/spaces/\(space)/nodes/\(device)/sessions/\(topic)/runs?limit=\(clampedLimit)&before=0&steps=lazy"
        }
        guard let chat = encodePathSegment(chatId) else { return nil }
        return "/api/spaces/\(space)/nodes/\(device)/chats/\(chat)?limit=\(clampedLimit)&before=0&steps=lazy"
    }

    static func peerHistoryPath(
        chatId: String,
        topicId: String?,
        limit: Int = 6
    ) -> String? {
        let clampedLimit = max(1, min(limit, 40))
        if let topicId, !topicId.isEmpty {
            guard let topic = encodePathSegment(topicId) else { return nil }
            return "/peer/v1/sessions/\(topic)/runs?limit=\(clampedLimit)&before=0&steps=lazy"
        }
        guard let chat = encodePathSegment(chatId) else { return nil }
        return "/peer/v1/chats/\(chat)?limit=\(clampedLimit)&before=0&steps=lazy"
    }

    static func sha256Hex(_ data: Data) -> String {
        let digest = SHA256.hash(data: data)
        var out = String()
        out.reserveCapacity(64)
        for byte in digest {
            let hi = byte >> 4
            let lo = byte & 0x0F
            out.append(hexChar(hi))
            out.append(hexChar(lo))
        }
        return out
    }

    private static func hexChar(_ nibble: UInt8) -> Character {
        let ascii: UInt8 = nibble < 10 ? (0x30 + nibble) : (0x61 + nibble - 10)
        return Character(UnicodeScalar(ascii))
    }

    static func signedRequest(
        origin: String,
        requestURI: String,
        method: String = "GET",
        token: String,
        privateKey: Data,
        body: Data = Data(),
        timestamp: Int64 = Int64(Date().timeIntervalSince1970),
        nonce: String = UUID().uuidString.lowercased()
    ) -> URLRequest? {
        guard let base = normalizedOrigin(origin),
              requestURI.hasPrefix("/"),
              !token.isEmpty,
              nonce.count == 36,
              privateKey.count == 64 || privateKey.count == 32,
              let url = URL(string: base + requestURI) else {
            return nil
        }
        let seed = privateKey.prefix(32)
        guard let signingKey = try? Curve25519.Signing.PrivateKey(rawRepresentation: seed) else {
            return nil
        }
        if privateKey.count == 64 && signingKey.publicKey.rawRepresentation != Data(privateKey.suffix(32)) {
            return nil
        }
        let auth = "Bearer \(token)"
        let ts = String(timestamp)
        let canonical = [
            "lever-device-v1",
            method,
            requestURI,
            ts,
            nonce,
            sha256Hex(Data(auth.utf8)),
            sha256Hex(body),
        ].joined(separator: "\n")
        guard let sig = try? signingKey.signature(for: Data(canonical.utf8)) else {
            return nil
        }
        var request = URLRequest(url: url)
        request.httpMethod = method
        request.cachePolicy = .reloadIgnoringLocalCacheData
        request.setValue(auth, forHTTPHeaderField: "Authorization")
        request.setValue(ts, forHTTPHeaderField: "X-Lever-Time")
        request.setValue(nonce, forHTTPHeaderField: "X-Lever-Nonce")
        request.setValue(LeverPushCrypto.encodeBase64URL(sig), forHTTPHeaderField: "X-Lever-Signature")
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        request.setValue("no-store", forHTTPHeaderField: "Cache-Control")
        if !body.isEmpty {
            request.httpBody = body
        }
        return request
    }
}

/// SPKI SHA-256 TLS leaf pinning matching `internal/remoteproto.VerifyPinnedPeerCert`.
enum LeverSPKIPinning {
    static func decodeCanonicalPin(_ rawPin: String) -> Data? {
        let pin = rawPin.trimmingCharacters(in: .whitespacesAndNewlines)
        guard pin.count == 43,
              !pin.contains("+"),
              !pin.contains("/"),
              !pin.contains("="),
              let raw = LeverPushCrypto.decodeBase64URL(pin),
              raw.count == 32,
              LeverPushCrypto.encodeBase64URL(raw) == pin else {
            return nil
        }
        return raw
    }

    static func verifyLeafDER(_ der: Data, expectedPin: String, now: Date = Date()) -> Bool {
        guard let expected = decodeCanonicalPin(expectedPin),
              let parsed = parseLeafDER(der),
              now >= parsed.notBefore,
              now < parsed.notAfter else {
            return false
        }
        let actual = Data(SHA256.hash(data: parsed.spki))
        guard actual.count == expected.count else { return false }
        var diff: UInt8 = 0
        for i in 0..<actual.count {
            diff |= actual[i] ^ expected[i]
        }
        return diff == 0
    }

    struct ParsedLeaf {
        let notBefore: Date
        let notAfter: Date
        let spki: Data
    }

    static func parseLeafDER(_ der: Data) -> ParsedLeaf? {
        let bytes = Array(der)
        var root = DERCursor(bytes: bytes, offset: 0, end: bytes.count)
        guard let cert = root.readTLV(expectedTag: 0x30),
              root.offset == bytes.count else {
            return nil
        }
        var certBody = DERCursor(bytes: bytes, offset: cert.valueRange.lowerBound, end: cert.valueRange.upperBound)
        guard let tbs = certBody.readTLV(expectedTag: 0x30) else { return nil }

        var tbsBody = DERCursor(bytes: bytes, offset: tbs.valueRange.lowerBound, end: tbs.valueRange.upperBound)
        // Optional explicit [0] version
        if tbsBody.peekTag() == 0xA0 {
            guard tbsBody.readTLV(expectedTag: 0xA0) != nil else { return nil }
        }
        // serialNumber (INTEGER), signature (SEQUENCE), issuer (SEQUENCE)
        guard tbsBody.readTLV(expectedTag: 0x02) != nil,
              tbsBody.readTLV(expectedTag: 0x30) != nil,
              tbsBody.readTLV(expectedTag: 0x30) != nil,
              let validity = tbsBody.readTLV(expectedTag: 0x30),
              tbsBody.readTLV(expectedTag: 0x30) != nil, // subject
              let spki = tbsBody.readTLV(expectedTag: 0x30) else {
            return nil
        }

        var valBody = DERCursor(bytes: bytes, offset: validity.valueRange.lowerBound, end: validity.valueRange.upperBound)
        guard let notBeforeTLV = valBody.readTLV(),
              let notAfterTLV = valBody.readTLV(),
              valBody.offset == valBody.end,
              let notBefore = parseASN1Time(tag: notBeforeTLV.tag, slice: bytes[notBeforeTLV.valueRange]),
              let notAfter = parseASN1Time(tag: notAfterTLV.tag, slice: bytes[notAfterTLV.valueRange]) else {
            return nil
        }
        return ParsedLeaf(
            notBefore: notBefore,
            notAfter: notAfter,
            spki: Data(bytes[spki.fullRange])
        )
    }

    private struct DERCursor {
        let bytes: [UInt8]
        var offset: Int
        let end: Int

        func peekTag() -> UInt8? {
            offset < end ? bytes[offset] : nil
        }

        mutating func readTLV(expectedTag: UInt8? = nil) -> (tag: UInt8, fullRange: Range<Int>, valueRange: Range<Int>)? {
            guard offset + 2 <= end else { return nil }
            let start = offset
            let tag = bytes[offset]
            if let expectedTag, tag != expectedTag { return nil }
            // Reject high-tag-number form (unused in standard X.509 TBSCertificate top fields).
            if (tag & 0x1F) == 0x1F { return nil }
            offset += 1

            let lenByte = bytes[offset]
            offset += 1
            let length: Int
            if lenByte < 0x80 {
                length = Int(lenByte)
            } else {
                let count = Int(lenByte & 0x7F)
                guard count >= 1, count <= 4, offset + count <= end else { return nil }
                // DER forbids leading zero length octets and non-minimal long form.
                if bytes[offset] == 0 { return nil }
                var acc: UInt64 = 0
                for _ in 0..<count {
                    acc = (acc << 8) | UInt64(bytes[offset])
                    offset += 1
                }
                guard acc >= 0x80, acc <= UInt64(end - offset) else { return nil }
                length = Int(acc)
            }
            guard length <= end - offset else { return nil }
            let valueStart = offset
            offset += length
            return (tag, start..<offset, valueStart..<offset)
        }
    }

    private static func parseASN1Time(tag: UInt8, slice: ArraySlice<UInt8>) -> Date? {
        guard let str = String(bytes: slice, encoding: .ascii), str.hasSuffix("Z") else {
            return nil
        }
        let digits = Array(str.utf8.dropLast())
        func parseInt(_ range: Range<Int>) -> Int? {
            guard range.upperBound <= digits.count else { return nil }
            var value = 0
            for b in digits[range] {
                guard b >= 0x30 && b <= 0x39 else { return nil }
                value = value * 10 + Int(b - 0x30)
            }
            return value
        }
        let year: Int
        let base: Int
        switch tag {
        case 0x17: // UTCTime: YYMMDDHHMMSSZ
            guard digits.count == 12, let yy = parseInt(0..<2) else { return nil }
            year = yy >= 50 ? (1900 + yy) : (2000 + yy)
            base = 2
        case 0x18: // GeneralizedTime: YYYYMMDDHHMMSSZ
            guard digits.count == 14, let yyyy = parseInt(0..<4) else { return nil }
            year = yyyy
            base = 4
        default:
            return nil
        }
        guard let month = parseInt(base..<(base + 2)), (1...12).contains(month),
              let day = parseInt((base + 2)..<(base + 4)), (1...31).contains(day),
              let hour = parseInt((base + 4)..<(base + 6)), (0...23).contains(hour),
              let minute = parseInt((base + 6)..<(base + 8)), (0...59).contains(minute),
              let second = parseInt((base + 8)..<(base + 10)), (0...59).contains(second) else {
            return nil
        }
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(secondsFromGMT: 0)!
        let comps = DateComponents(year: year, month: month, day: day, hour: hour, minute: minute, second: second)
        guard let date = calendar.date(from: comps) else { return nil }
        // Confirm calendar did not roll over invalid days such as Feb 30.
        let roundTrip = calendar.dateComponents([.year, .month, .day, .hour, .minute, .second], from: date)
        guard roundTrip.year == year, roundTrip.month == month, roundTrip.day == day else {
            return nil
        }
        return date
    }
}

/// Metadata header persisted ahead of raw `PeerHistory` JSON bytes in the App Group staging folder.
struct StagedPushMeta: Codable, Sendable, Equatable {
    let version: Int
    let hubId: String
    let spaceId: String
    let deviceId: String
    let chatId: String
    let topicId: String?
    let noticeKind: String?
    let runId: String?
    let requestId: String?
    let fromCache: Bool
    let fetchedAt: Int64

    static let currentVersion = 1
}

struct StagedPushEntry: Sendable {
    let meta: StagedPushMeta
    let body: Data
}

/// File-based App Group staging store shared between the Notification Service Extension
/// and the main app. Avoids cross-process SQLite WAL locks (`0xdead10cc`) during suspension.
enum LeverPushPrefetchStore {
    static let appGroupID = "group.app.lever.mobile"
    static let maxBodyBytes = 1_500_000
    static let maxFiles = 32
    static let defaultMaxAge: TimeInterval = 24 * 3600
    private static let fileExtension = "stage"
    private static let maxHeaderBytes = 8 * 1024

    static func containerDirectory(override: URL? = nil) -> URL? {
        if let override { return override }
        return FileManager.default
            .containerURL(forSecurityApplicationGroupIdentifier: appGroupID)?
            .appendingPathComponent("Library/Caches/PushPrefetch", isDirectory: true)
    }

    static var isAvailable: Bool {
        containerDirectory() != nil
    }

    private static func fileName(spaceId: String, deviceId: String, chatId: String, topicId: String?) -> String {
        let key = "\(spaceId)|\(deviceId)|\(chatId)|\(topicId ?? "")"
        let prefix = LeverHubSigner.sha256Hex(Data(key.utf8)).prefix(32)
        return "\(prefix).\(fileExtension)"
    }

    static func looksLikeJSONObject(_ data: Data) -> Bool {
        for byte in data {
            switch byte {
            case 0x20, 0x09, 0x0A, 0x0D:
                continue
            case 0x7B: // '{'
                return true
            default:
                return false
            }
        }
        return false
    }

    @discardableResult
    static func save(meta: StagedPushMeta, body: Data, directory: URL? = nil) -> Bool {
        guard meta.version == StagedPushMeta.currentVersion,
              !meta.spaceId.isEmpty,
              !meta.deviceId.isEmpty,
              !meta.chatId.isEmpty,
              !body.isEmpty,
              body.count <= maxBodyBytes,
              looksLikeJSONObject(body),
              let dir = containerDirectory(override: directory),
              let header = try? JSONEncoder().encode(meta),
              header.count <= maxHeaderBytes,
              !header.contains(0x0A) else {
            return false
        }
        let fm = FileManager.default
        do {
            try fm.createDirectory(at: dir, withIntermediateDirectories: true)
            var blob = Data(capacity: header.count + 1 + body.count)
            blob.append(header)
            blob.append(0x0A)
            blob.append(body)
            let url = dir.appendingPathComponent(
                fileName(spaceId: meta.spaceId, deviceId: meta.deviceId, chatId: meta.chatId, topicId: meta.topicId),
                isDirectory: false
            )
            #if os(iOS)
            let options: Data.WritingOptions = [.atomic, .completeFileProtectionUntilFirstUserAuthentication]
            #else
            let options: Data.WritingOptions = [.atomic]
            #endif
            try blob.write(to: url, options: options)
            pruneOverflow(in: dir, limit: maxFiles)
            return true
        } catch {
            return false
        }
    }

    static func hasFreshTarget(
        spaceId: String,
        deviceId: String,
        chatId: String,
        topicId: String?,
        expectedKind: String? = nil,
        expectedRunId: String? = nil,
        expectedRequestId: String? = nil,
        maxAge: TimeInterval = 30,
        directory: URL? = nil,
        now: Date = Date()
    ) -> Bool {
        guard let dir = containerDirectory(override: directory) else { return false }
        let url = dir.appendingPathComponent(
            fileName(spaceId: spaceId, deviceId: deviceId, chatId: chatId, topicId: topicId),
            isDirectory: false
        )
        guard let meta = readMetaOnly(at: url) else { return false }
        let age = now.timeIntervalSince1970 - TimeInterval(meta.fetchedAt)
        guard age >= -60, age <= maxAge else { return false }
        if let expectedKind, !expectedKind.isEmpty, meta.noticeKind != expectedKind {
            return false
        }
        if let expectedRunId, !expectedRunId.isEmpty, meta.runId != expectedRunId {
            return false
        }
        if let expectedRequestId, !expectedRequestId.isEmpty {
            if meta.requestId != expectedRequestId { return false }
        } else if expectedKind != nil, let stagedReq = meta.requestId, !stagedReq.isEmpty {
            return false
        }
        return true
    }

    static func consumeTarget(
        spaceId: String?,
        deviceId: String,
        chatId: String,
        topicId: String?,
        maxAge: TimeInterval = defaultMaxAge,
        directory: URL? = nil,
        now: Date = Date()
    ) -> [StagedPushEntry] {
        guard let dir = containerDirectory(override: directory) else { return [] }
        let fm = FileManager.default
        if let spaceId, !spaceId.isEmpty {
            let url = dir.appendingPathComponent(
                fileName(spaceId: spaceId, deviceId: deviceId, chatId: chatId, topicId: topicId),
                isDirectory: false
            )
            guard fm.fileExists(atPath: url.path) else { return [] }
            let entry = readEntry(at: url, maxAge: maxAge, now: now)
            try? fm.removeItem(at: url)
            if let entry,
               entry.meta.deviceId == deviceId,
               entry.meta.chatId == chatId,
               (entry.meta.topicId ?? "") == (topicId ?? "") {
                return [entry]
            }
            return []
        }

        let urls = stageFiles(in: dir)
        var matched: [StagedPushEntry] = []
        for url in urls {
            guard let meta = readMetaOnly(at: url) else {
                try? fm.removeItem(at: url)
                continue
            }
            guard meta.deviceId == deviceId,
                  meta.chatId == chatId,
                  (meta.topicId ?? "") == (topicId ?? "") else {
                continue
            }
            let entry = readEntry(at: url, maxAge: maxAge, now: now)
            try? fm.removeItem(at: url)
            if let entry {
                matched.append(entry)
            }
        }
        return matched.sorted { $0.meta.fetchedAt < $1.meta.fetchedAt }
    }

    static func consumeAll(
        maxAge: TimeInterval = defaultMaxAge,
        directory: URL? = nil,
        now: Date = Date()
    ) -> [StagedPushEntry] {
        guard let dir = containerDirectory(override: directory) else { return [] }
        let fm = FileManager.default
        var entries: [StagedPushEntry] = []
        for url in stageFiles(in: dir) {
            let entry = readEntry(at: url, maxAge: maxAge, now: now)
            try? fm.removeItem(at: url)
            if let entry {
                entries.append(entry)
            }
        }
        return entries.sorted { $0.meta.fetchedAt < $1.meta.fetchedAt }
    }

    static func retainDevices(_ retained: Set<String>, directory: URL? = nil) {
        guard let dir = containerDirectory(override: directory) else { return }
        let fm = FileManager.default
        for url in stageFiles(in: dir) {
            guard let meta = readMetaOnly(at: url), retained.contains(meta.deviceId) else {
                try? fm.removeItem(at: url)
                continue
            }
        }
    }

    static func clearAll(directory: URL? = nil) {
        guard let dir = containerDirectory(override: directory) else { return }
        try? FileManager.default.removeItem(at: dir)
    }

    private static func stageFiles(in dir: URL) -> [URL] {
        let urls = (try? FileManager.default.contentsOfDirectory(
            at: dir,
            includingPropertiesForKeys: nil,
            options: [.skipsHiddenFiles]
        )) ?? []
        return urls.filter { $0.pathExtension == fileExtension }
    }

    private static func readMetaOnly(at url: URL) -> StagedPushMeta? {
        guard let handle = try? FileHandle(forReadingFrom: url) else { return nil }
        defer { try? handle.close() }
        guard let head = try? handle.read(upToCount: maxHeaderBytes + 1),
              let nl = head.firstIndex(of: 0x0A),
              let meta = try? JSONDecoder().decode(StagedPushMeta.self, from: head[..<nl]),
              meta.version == StagedPushMeta.currentVersion else {
            return nil
        }
        return meta
    }

    private static func readEntry(at url: URL, maxAge: TimeInterval, now: Date) -> StagedPushEntry? {
        guard let attrs = try? FileManager.default.attributesOfItem(atPath: url.path),
              let size = attrs[.size] as? Int,
              size > 2,
              size <= maxHeaderBytes + 1 + maxBodyBytes,
              let raw = try? Data(contentsOf: url),
              let nl = raw.firstIndex(of: 0x0A),
              nl <= maxHeaderBytes,
              let meta = try? JSONDecoder().decode(StagedPushMeta.self, from: raw[..<nl]),
              meta.version == StagedPushMeta.currentVersion else {
            return nil
        }
        let age = now.timeIntervalSince1970 - TimeInterval(meta.fetchedAt)
        guard age >= -300, age <= maxAge else { return nil }
        let bodyStart = raw.index(after: nl)
        let body = Data(raw[bodyStart...])
        guard !body.isEmpty, body.count <= maxBodyBytes, looksLikeJSONObject(body) else {
            return nil
        }
        return StagedPushEntry(meta: meta, body: body)
    }

    private static func pruneOverflow(in dir: URL, limit: Int) {
        let files = stageFiles(in: dir)
        guard files.count > limit else { return }
        let sorted = files.sorted { a, b in
            let ta = readMetaOnly(at: a)?.fetchedAt ?? 0
            let tb = readMetaOnly(at: b)?.fetchedAt ?? 0
            return ta < tb
        }
        for url in sorted.prefix(files.count - limit) {
            try? FileManager.default.removeItem(at: url)
        }
    }
}

/// Lightweight terminal-run push receipt persisted by NSE (and background wakeups) inside the
/// shared App Group regardless of whether HTTP prefetch succeeded or the device uses Direct LAN.
/// Lets the main app immediately show an honest "completed · syncing result" transition instead
/// of stale cached "running" UI on Frame 0.
struct StagedPushReceipt: Codable, Sendable, Equatable {
    let version: Int
    let hubId: String
    let spaceId: String
    let deviceId: String
    let chatId: String
    let sessionId: String?
    let runId: String?
    let kind: String
    let subKind: String?
    let receivedAt: Int64

    static let currentVersion = 1
}

enum LeverPushReceiptStore {
    static let maxFiles = 64
    static let defaultMaxAge: TimeInterval = 5 * 60
    private static let fileExtension = "receipt"
    private static let maxFileBytes = 8 * 1024

    static func containerDirectory(override: URL? = nil) -> URL? {
        if let override { return override }
        return FileManager.default
            .containerURL(forSecurityApplicationGroupIdentifier: LeverPushPrefetchStore.appGroupID)?
            .appendingPathComponent("Library/Caches/PushReceipts", isDirectory: true)
    }

    static func isTerminalRunNotice(_ notice: DecryptedPushNotice) -> Bool {
        guard notice.kind == "result" || notice.kind == "failure",
              notice.subKind != "script_notice",
              !notice.deviceId.isEmpty,
              let chatId = notice.chatId, !chatId.isEmpty else {
            return false
        }
        return true
    }

    private static func fileName(
        spaceId: String,
        deviceId: String,
        chatId: String,
        sessionId: String?,
        runId: String?
    ) -> String {
        let key = "\(spaceId)|\(deviceId)|\(chatId)|\(sessionId ?? "")|\(runId ?? "")"
        let prefix = LeverHubSigner.sha256Hex(Data(key.utf8)).prefix(32)
        return "\(prefix).\(fileExtension)"
    }

    @discardableResult
    static func save(
        notice: DecryptedPushNotice,
        now: Date = Date(),
        directory: URL? = nil
    ) -> Bool {
        guard isTerminalRunNotice(notice),
              !notice.spaceId.isEmpty,
              let chatId = notice.chatId,
              let dir = containerDirectory(override: directory) else {
            return false
        }
        let sessionId = (notice.sessionId?.isEmpty == false) ? notice.sessionId : nil
        let runId = (notice.runId?.isEmpty == false) ? notice.runId : nil
        let receipt = StagedPushReceipt(
            version: StagedPushReceipt.currentVersion,
            hubId: notice.hubId,
            spaceId: notice.spaceId,
            deviceId: notice.deviceId,
            chatId: chatId,
            sessionId: sessionId,
            runId: runId,
            kind: notice.kind,
            subKind: (notice.subKind?.isEmpty == false) ? notice.subKind : nil,
            receivedAt: Int64(now.timeIntervalSince1970)
        )
        guard let data = try? JSONEncoder().encode(receipt),
              data.count <= maxFileBytes else {
            return false
        }
        let fm = FileManager.default
        do {
            try fm.createDirectory(at: dir, withIntermediateDirectories: true)
            let url = dir.appendingPathComponent(
                fileName(
                    spaceId: receipt.spaceId,
                    deviceId: receipt.deviceId,
                    chatId: receipt.chatId,
                    sessionId: receipt.sessionId,
                    runId: receipt.runId
                ),
                isDirectory: false
            )
            #if os(iOS)
            let options: Data.WritingOptions = [.atomic, .completeFileProtectionUntilFirstUserAuthentication]
            #else
            let options: Data.WritingOptions = [.atomic]
            #endif
            try data.write(to: url, options: options)
            pruneOverflow(in: dir, limit: maxFiles)
            return true
        } catch {
            return false
        }
    }

    static func consumeAll(
        maxAge: TimeInterval = defaultMaxAge,
        directory: URL? = nil,
        now: Date = Date()
    ) -> [StagedPushReceipt] {
        guard let dir = containerDirectory(override: directory) else { return [] }
        let fm = FileManager.default
        var receipts: [StagedPushReceipt] = []
        for url in receiptFiles(in: dir) {
            let receipt = readReceipt(at: url, maxAge: maxAge, now: now)
            try? fm.removeItem(at: url)
            if let receipt {
                receipts.append(receipt)
            }
        }
        return receipts.sorted { $0.receivedAt < $1.receivedAt }
    }

    static func retainDevices(_ retained: Set<String>, directory: URL? = nil) {
        guard let dir = containerDirectory(override: directory) else { return }
        let fm = FileManager.default
        for url in receiptFiles(in: dir) {
            guard let receipt = readReceiptUnchecked(at: url),
                  retained.contains(receipt.deviceId) else {
                try? fm.removeItem(at: url)
                continue
            }
        }
    }

    static func clearAll(directory: URL? = nil) {
        guard let dir = containerDirectory(override: directory) else { return }
        try? FileManager.default.removeItem(at: dir)
    }

    private static func receiptFiles(in dir: URL) -> [URL] {
        let urls = (try? FileManager.default.contentsOfDirectory(
            at: dir,
            includingPropertiesForKeys: nil,
            options: [.skipsHiddenFiles]
        )) ?? []
        return urls.filter { $0.pathExtension == fileExtension }
    }

    private static func readReceiptUnchecked(at url: URL) -> StagedPushReceipt? {
        guard let attrs = try? FileManager.default.attributesOfItem(atPath: url.path),
              let size = attrs[.size] as? Int,
              size > 2,
              size <= maxFileBytes,
              let raw = try? Data(contentsOf: url),
              let receipt = try? JSONDecoder().decode(StagedPushReceipt.self, from: raw),
              receipt.version == StagedPushReceipt.currentVersion,
              receipt.kind == "result" || receipt.kind == "failure",
              receipt.subKind != "script_notice",
              !receipt.deviceId.isEmpty,
              !receipt.chatId.isEmpty else {
            return nil
        }
        return receipt
    }

    private static func readReceipt(at url: URL, maxAge: TimeInterval, now: Date) -> StagedPushReceipt? {
        guard let receipt = readReceiptUnchecked(at: url) else {
            return nil
        }
        let age = now.timeIntervalSince1970 - TimeInterval(receipt.receivedAt)
        guard age >= -300, age <= maxAge else { return nil }
        return receipt
    }

    private static func pruneOverflow(in dir: URL, limit: Int) {
        let files = receiptFiles(in: dir)
        guard files.count > limit else { return }
        let sorted = files.sorted { a, b in
            let ta = readReceiptUnchecked(at: a)?.receivedAt ?? 0
            let tb = readReceiptUnchecked(at: b)?.receivedAt ?? 0
            return ta < tb
        }
        for url in sorted.prefix(files.count - limit) {
            try? FileManager.default.removeItem(at: url)
        }
    }
}

/// Low-memory Hub & Blind Relay (`web-e2ee-v1`) conversation tail prefetcher
/// designed for iOS Notification Service Extension (strict 24 MB sandbox).
enum LeverPushPrefetcher {
    static let defaultLimit = 6
    static let defaultTimeout: TimeInterval = 4.5
    fileprivate static let cloudConfigAccount = "lever.cloud.config.v1"
    fileprivate static let relayConfigAccount = "lever.relay.config.v1"

    fileprivate static func loadCloudConfig() -> StoredCloudPrefetchConfig? {
        guard let raw = LeverPushCrypto.readKeychainString(account: cloudConfigAccount),
              let data = raw.data(using: .utf8) else {
            return nil
        }
        return try? JSONDecoder().decode(StoredCloudPrefetchConfig.self, from: data)
    }

    fileprivate static func loadRelayConfig() -> StoredRelayPrefetchConfig? {
        guard let raw = LeverPushCrypto.readKeychainString(account: relayConfigAccount),
              let data = raw.data(using: .utf8) else {
            return nil
        }
        return try? JSONDecoder().decode(StoredRelayPrefetchConfig.self, from: data)
    }

    static func canPrefetch(_ verified: VerifiedPushNotice, directory: URL? = nil) -> Bool {
        let notice = verified.notice
        guard notice.kind != "test",
              let chatId = notice.chatId, !chatId.isEmpty,
              !notice.spaceId.isEmpty,
              !notice.deviceId.isEmpty,
              let key = verified.account.key, key.count == 64 || key.count == 32,
              LeverPushPrefetchStore.containerDirectory(override: directory) != nil else {
            return false
        }
        if verified.account.isDirect {
            guard let grant = verified.account.directGrant, !grant.isEmpty,
                  let hostPub = verified.account.membership.hub.publicKey, hostPub.count == 32,
                  !verified.account.membership.deviceId.isEmpty else {
                return false
            }
            if loadCloudConfig()?.isUsable == true { return true }
            if loadRelayConfig()?.isUsable == true { return true }
            return false
        }
        guard let origin = verified.account.origin,
              LeverHubSigner.normalizedOrigin(origin) != nil,
              !verified.account.membership.token.isEmpty else {
            return false
        }
        return true
    }

    @discardableResult
    static func prefetch(
        verified: VerifiedPushNotice,
        limit: Int = defaultLimit,
        timeout: TimeInterval = defaultTimeout,
        directory: URL? = nil
    ) async -> Bool {
        guard canPrefetch(verified, directory: directory),
              let chatId = verified.notice.chatId,
              let key = verified.account.key else {
            return false
        }
        let notice = verified.notice
        let topicId = (notice.sessionId?.isEmpty == false) ? notice.sessionId : nil

        if verified.account.isDirect {
            guard let body = await WebE2EERelayPrefetcher.fetchHistory(
                verified: verified,
                chatId: chatId,
                topicId: topicId,
                limit: limit,
                timeout: timeout
            ) else {
                return false
            }
            let meta = StagedPushMeta(
                version: StagedPushMeta.currentVersion,
                hubId: notice.hubId,
                spaceId: notice.spaceId,
                deviceId: notice.deviceId,
                chatId: chatId,
                topicId: topicId,
                noticeKind: notice.kind.isEmpty ? nil : notice.kind,
                runId: (notice.runId?.isEmpty == false) ? notice.runId : nil,
                requestId: (notice.requestId?.isEmpty == false) ? notice.requestId : nil,
                fromCache: false,
                fetchedAt: Int64(Date().timeIntervalSince1970)
            )
            return LeverPushPrefetchStore.save(meta: meta, body: body, directory: directory)
        }

        guard let origin = verified.account.origin,
              let requestURI = LeverHubSigner.historyRequestURI(
                spaceId: notice.spaceId,
                deviceId: notice.deviceId,
                chatId: chatId,
                topicId: topicId,
                limit: limit
              ),
              var request = LeverHubSigner.signedRequest(
                origin: origin,
                requestURI: requestURI,
                token: verified.account.membership.token,
                privateKey: key
              ) else {
            return false
        }
        request.timeoutInterval = timeout

        let tlsPin = verified.account.membership.tlsPin?.trimmingCharacters(in: .whitespacesAndNewlines)
        let activePin = (tlsPin?.isEmpty == false) ? tlsPin : nil
        if let activePin, LeverSPKIPinning.decodeCanonicalPin(activePin) == nil {
            return false
        }

        guard let response = await BoundedHTTPFetcher.fetch(
            request: request,
            tlsPin: activePin,
            timeout: timeout,
            maxBytes: LeverPushPrefetchStore.maxBodyBytes
        ) else {
            return false
        }

        let meta = StagedPushMeta(
            version: StagedPushMeta.currentVersion,
            hubId: notice.hubId,
            spaceId: notice.spaceId,
            deviceId: notice.deviceId,
            chatId: chatId,
            topicId: topicId,
            noticeKind: notice.kind.isEmpty ? nil : notice.kind,
            runId: (notice.runId?.isEmpty == false) ? notice.runId : nil,
            requestId: (notice.requestId?.isEmpty == false) ? notice.requestId : nil,
            fromCache: response.fromCache,
            fetchedAt: Int64(Date().timeIntervalSince1970)
        )
        return LeverPushPrefetchStore.save(meta: meta, body: response.body, directory: directory)
    }
}

private final class BoundedHTTPFetcher: NSObject, URLSessionDataDelegate, @unchecked Sendable {
    struct Response: Sendable {
        let body: Data
        let fromCache: Bool
    }

    private let tlsPin: String?
    private let maxBytes: Int
    private let lock = NSLock()
    private var buffer = Data()
    private var fromCache = false
    private var statusOK = false
    private var continuation: CheckedContinuation<Response?, Never>?
    private var session: URLSession?
    private var finished = false

    private init(tlsPin: String?, maxBytes: Int) {
        self.tlsPin = tlsPin
        self.maxBytes = maxBytes
    }

    static func fetch(
        request: URLRequest,
        tlsPin: String?,
        timeout: TimeInterval,
        maxBytes: Int
    ) async -> Response? {
        let fetcher = BoundedHTTPFetcher(tlsPin: tlsPin, maxBytes: maxBytes)
        return await withTaskCancellationHandler {
            await withCheckedContinuation { continuation in
                fetcher.start(request: request, timeout: timeout, continuation: continuation)
            }
        } onCancel: {
            fetcher.cancel()
        }
    }

    private func start(
        request: URLRequest,
        timeout: TimeInterval,
        continuation: CheckedContinuation<Response?, Never>
    ) {
        let config = URLSessionConfiguration.ephemeral
        config.timeoutIntervalForRequest = timeout
        config.timeoutIntervalForResource = timeout
        config.waitsForConnectivity = false
        config.httpMaximumConnectionsPerHost = 1
        config.urlCache = nil
        config.httpCookieStorage = nil
        config.requestCachePolicy = .reloadIgnoringLocalCacheData

        let queue = OperationQueue()
        queue.maxConcurrentOperationCount = 1
        let createdSession = URLSession(configuration: config, delegate: self, delegateQueue: queue)

        lock.lock()
        if finished {
            lock.unlock()
            createdSession.invalidateAndCancel()
            continuation.resume(returning: nil)
            return
        }
        self.continuation = continuation
        self.session = createdSession
        lock.unlock()

        createdSession.dataTask(with: request).resume()
    }

    private func cancel() {
        complete(with: nil)
    }

    private func complete(with result: Response?) {
        lock.lock()
        guard !finished else {
            lock.unlock()
            return
        }
        finished = true
        let cont = continuation
        let activeSession = session
        continuation = nil
        session = nil
        buffer = Data()
        lock.unlock()

        activeSession?.invalidateAndCancel()
        cont?.resume(returning: result)
    }

    func urlSession(
        _ session: URLSession,
        didReceive challenge: URLAuthenticationChallenge,
        completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void
    ) {
        guard challenge.protectionSpace.authenticationMethod == NSURLAuthenticationMethodServerTrust else {
            completionHandler(.performDefaultHandling, nil)
            return
        }
        guard let tlsPin else {
            completionHandler(.performDefaultHandling, nil)
            return
        }
        guard let trust = challenge.protectionSpace.serverTrust,
              let chain = SecTrustCopyCertificateChain(trust) as? [SecCertificate],
              let leaf = chain.first else {
            completionHandler(.cancelAuthenticationChallenge, nil)
            return
        }
        let der = SecCertificateCopyData(leaf) as Data
        if LeverSPKIPinning.verifyLeafDER(der, expectedPin: tlsPin) {
            completionHandler(.useCredential, URLCredential(trust: trust))
        } else {
            completionHandler(.cancelAuthenticationChallenge, nil)
        }
    }

    func urlSession(
        _ session: URLSession,
        task: URLSessionTask,
        willPerformHTTPRedirection response: HTTPURLResponse,
        newRequest request: URLRequest,
        completionHandler: @escaping (URLRequest?) -> Void
    ) {
        // Match Go `remoteproto.Client`: never forward signed headers across redirects.
        completionHandler(nil)
    }

    func urlSession(
        _ session: URLSession,
        dataTask: URLSessionDataTask,
        didReceive response: URLResponse,
        completionHandler: @escaping (URLSession.ResponseDisposition) -> Void
    ) {
        guard let http = response as? HTTPURLResponse,
              http.statusCode == 200 else {
            completionHandler(.cancel)
            return
        }
        if http.expectedContentLength > Int64(maxBytes) {
            completionHandler(.cancel)
            return
        }
        let source = http.value(forHTTPHeaderField: "X-Lever-Source")
        let cached = source?.caseInsensitiveCompare("cache") == .orderedSame
        lock.lock()
        statusOK = true
        fromCache = cached
        if http.expectedContentLength > 0 {
            buffer.reserveCapacity(min(Int(http.expectedContentLength), maxBytes))
        }
        lock.unlock()
        completionHandler(.allow)
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
        lock.lock()
        let overflow = !statusOK || (buffer.count + data.count > maxBytes)
        if !overflow {
            buffer.append(data)
        }
        lock.unlock()
        if overflow {
            dataTask.cancel()
        }
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        guard error == nil else {
            complete(with: nil)
            return
        }
        lock.lock()
        let ok = statusOK && !buffer.isEmpty && buffer.count <= maxBytes
        let body = ok ? buffer : Data()
        let cached = fromCache
        lock.unlock()
        complete(with: ok ? Response(body: body, fromCache: cached) : nil)
    }
}

/// Pure-Swift `web-e2ee` v2 Blind Relay prefetcher for iOS Notification Service Extension.
/// Connects directly to Lever Cloud or Standalone `lever-relay` over WebSocket + CryptoKit
/// (P-256 ECDH + Ed25519 full-transcript pinning + HKDF-SHA256 + AES-256-GCM + binary mux)
/// with <2 MB memory overhead so lockscreen push taps render fresh conversations on Frame 0.
private enum WebE2EERelayPrefetcher {
    private static let framePing: UInt8 = 0x01
    private static let framePong: UInt8 = 0x02
    private static let frameGoAway: UInt8 = 0x03
    private static let frameReqHead: UInt8 = 0x10
    private static let frameResHead: UInt8 = 0x12
    private static let frameResBody: UInt8 = 0x13
    private static let frameStreamRst: UInt8 = 0x14
    private static let flagFIN: UInt8 = 0x01
    private struct RelayTarget: Sendable {
        let wsURL: URL
        let ticket: String
        let tlsPin: String?
        let clientDeviceId: String
    }

    private struct ConnectTicketPayload: Decodable {
        struct RelayInfo: Decodable {
            let endpoint: String
        }
        let ticket: String
        let relay: RelayInfo
        let customRelayUrl: String?
    }

    private struct ClientHello: Encodable {
        let v: Int
        let clientEphemeralPub: String
        let clientNonce: String
        let authMode: String
        let grant: String
        let signature: String
    }

    private struct ServerHello: Decodable {
        let ok: Bool
        let hostId: String?
        let spaceId: String?
        let hostEphemeralPub: String?
        let serverNonce: String?
        let signature: String?
    }

    private struct ReqHead: Encodable {
        let method: String
        let path: String
    }

    private struct ResHead: Decodable {
        let status: Int?
    }

    static func fetchHistory(
        verified: VerifiedPushNotice,
        chatId: String,
        topicId: String?,
        limit: Int,
        timeout: TimeInterval
    ) async -> Data? {
        guard let grant = verified.account.directGrant, !grant.isEmpty,
              let hostPubRaw = verified.account.membership.hub.publicKey, hostPubRaw.count == 32,
              let hostPub = try? Curve25519.Signing.PublicKey(rawRepresentation: hostPubRaw),
              let privRaw = verified.account.key, privRaw.count == 64 || privRaw.count == 32,
              let signingKey = try? Curve25519.Signing.PrivateKey(rawRepresentation: privRaw.prefix(32)),
              let peerPath = LeverHubSigner.peerHistoryPath(chatId: chatId, topicId: topicId, limit: limit) else {
            return nil
        }
        if privRaw.count == 64 && signingKey.publicKey.rawRepresentation != Data(privRaw.suffix(32)) {
            return nil
        }

        let clientDeviceId = verified.account.membership.deviceId
        let targetHostId = verified.notice.deviceId
        let deadline = Date().addingTimeInterval(max(1.0, timeout))

        guard let target = await resolveRelayTarget(
            clientDeviceId: clientDeviceId,
            targetHostId: targetHostId,
            signingKey: signingKey,
            deadline: deadline
        ) else {
            return nil
        }

        let remaining = deadline.timeIntervalSinceNow
        guard remaining > 0.4 else { return nil }

        return await runWebE2EERequest(
            target: target,
            targetHostId: targetHostId,
            hostPub: hostPub,
            grant: grant,
            signingKey: signingKey,
            peerPath: peerPath,
            timeout: remaining
        )
    }

    private static func resolveRelayTarget(
        clientDeviceId: String,
        targetHostId: String,
        signingKey: Curve25519.Signing.PrivateKey,
        deadline: Date
    ) async -> RelayTarget? {
        if let cloud = LeverPushPrefetcher.loadCloudConfig(), cloud.isUsable,
           let base = LeverHubSigner.normalizedOrigin(cloud.controlPlaneUrl ?? "https://api.lever.wang"),
           let accessToken = cloud.accessToken?.trimmingCharacters(in: .whitespacesAndNewlines), !accessToken.isEmpty {
            let ticketTimeout = min(2.4, max(0.8, deadline.timeIntervalSinceNow - 1.2))
            if let ct = await mintCloudConnectTicket(
                controlPlaneOrigin: base,
                accessToken: accessToken,
                clientDeviceId: clientDeviceId,
                targetHostId: targetHostId,
                signingKey: signingKey,
                timeout: ticketTimeout
            ) {
                let rawEndpoint = (ct.customRelayUrl?.isEmpty == false) ? ct.customRelayUrl! : ct.relay.endpoint
                if let wsURL = buildRelayConnectWSURL(endpoint: rawEndpoint, clientDeviceId: clientDeviceId, targetHostId: targetHostId) {
                    let pin = cloud.relayTlsPin?.trimmingCharacters(in: .whitespacesAndNewlines)
                    let validPin: String? = {
                        guard let pin, !pin.isEmpty else { return nil }
                        return LeverSPKIPinning.decodeCanonicalPin(pin) != nil ? pin : nil
                    }()
                    if pin == nil || pin?.isEmpty == true || validPin != nil {
                        return RelayTarget(wsURL: wsURL, ticket: ct.ticket, tlsPin: validPin, clientDeviceId: clientDeviceId)
                    }
                }
            }
        }

        if let relay = LeverPushPrefetcher.loadRelayConfig(), relay.isUsable,
           let endpoint = relay.endpoint,
           let secret = relay.secret?.trimmingCharacters(in: .whitespacesAndNewlines), !secret.isEmpty,
           let wsURL = buildRelayConnectWSURL(endpoint: endpoint, clientDeviceId: clientDeviceId, targetHostId: targetHostId) {
            let pin = relay.tlsPin?.trimmingCharacters(in: .whitespacesAndNewlines)
            if let pin, !pin.isEmpty, LeverSPKIPinning.decodeCanonicalPin(pin) == nil {
                return nil
            }
            return RelayTarget(
                wsURL: wsURL,
                ticket: secret,
                tlsPin: (pin?.isEmpty == false) ? pin : nil,
                clientDeviceId: clientDeviceId
            )
        }
        return nil
    }

    private static func mintCloudConnectTicket(
        controlPlaneOrigin: String,
        accessToken: String,
        clientDeviceId: String,
        targetHostId: String,
        signingKey: Curve25519.Signing.PrivateKey,
        timeout: TimeInterval
    ) async -> ConnectTicketPayload? {
        let path = "/v1/relay/connect-ticket"
        guard let url = URL(string: controlPlaneOrigin + path) else { return nil }
        let payload: [String: String] = [
            "clientDeviceId": clientDeviceId,
            "targetHostId": targetHostId,
            "protocol": "web-e2ee-v1",
        ]
        guard let body = try? JSONSerialization.data(withJSONObject: payload, options: []) else {
            return nil
        }
        let ts = String(Int64(Date().timeIntervalSince1970))
        let canonical = [
            "lever-device-pop-v1",
            "POST",
            path,
            clientDeviceId,
            ts,
            LeverHubSigner.sha256Hex(body),
        ].joined(separator: "\n")
        guard let sig = try? signingKey.signature(for: Data(canonical.utf8)) else { return nil }

        var req = URLRequest(url: url)
        req.httpMethod = "POST"
        req.httpBody = body
        req.timeoutInterval = timeout
        req.setValue("Bearer \(accessToken)", forHTTPHeaderField: "Authorization")
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        req.setValue(clientDeviceId, forHTTPHeaderField: "X-Lever-Device-ID")
        req.setValue(ts, forHTTPHeaderField: "X-Lever-Timestamp")
        req.setValue(LeverPushCrypto.encodeBase64URL(sig), forHTTPHeaderField: "X-Lever-Signature")

        guard let resp = await BoundedHTTPFetcher.fetch(
            request: req,
            tlsPin: nil,
            timeout: timeout,
            maxBytes: 64 * 1024
        ) else {
            return nil
        }
        return try? JSONDecoder().decode(ConnectTicketPayload.self, from: resp.body)
    }

    private static func buildRelayConnectWSURL(endpoint: String, clientDeviceId: String, targetHostId: String) -> URL? {
        guard let normalized = LeverHubSigner.normalizedOrigin(endpoint),
              var comps = URLComponents(string: normalized + "/relay/v1/connect") else {
            return nil
        }
        comps.scheme = (comps.scheme == "http") ? "ws" : "wss"
        comps.queryItems = [
            URLQueryItem(name: "deviceId", value: clientDeviceId),
            URLQueryItem(name: "targetHostId", value: targetHostId),
            URLQueryItem(name: "protocol", value: "web-e2ee-v1"),
        ]
        return comps.url
    }

    private static func runWebE2EERequest(
        target: RelayTarget,
        targetHostId: String,
        hostPub: Curve25519.Signing.PublicKey,
        grant: String,
        signingKey: Curve25519.Signing.PrivateKey,
        peerPath: String,
        timeout: TimeInterval
    ) async -> Data? {
        let config = URLSessionConfiguration.ephemeral
        config.timeoutIntervalForRequest = timeout
        config.timeoutIntervalForResource = timeout
        config.waitsForConnectivity = false
        config.urlCache = nil
        config.httpCookieStorage = nil

        let delegate = PinnedWSDelegate(tlsPin: target.tlsPin)
        let session = URLSession(configuration: config, delegate: delegate, delegateQueue: nil)
        defer { session.invalidateAndCancel() }

        var wsReq = URLRequest(url: target.wsURL)
        wsReq.timeoutInterval = timeout
        wsReq.setValue("lever-ticket.\(target.ticket)", forHTTPHeaderField: "Sec-WebSocket-Protocol")
        wsReq.setValue(target.clientDeviceId, forHTTPHeaderField: "X-Lever-Device-ID")
        wsReq.setValue(targetHostId, forHTTPHeaderField: "X-Lever-Target-Host")
        wsReq.setValue("web-e2ee-v1", forHTTPHeaderField: "X-Lever-Protocol")

        let ws = session.webSocketTask(with: wsReq)
        ws.maximumMessageSize = LeverPushPrefetchStore.maxBodyBytes + 64 * 1024
        ws.resume()
        defer { ws.cancel(with: .goingAway, reason: nil) }

        return await withTaskGroup(of: Data?.self) { group in
            group.addTask {
                await performE2EEExchange(
                    ws: ws,
                    targetHostId: targetHostId,
                    hostPub: hostPub,
                    grant: grant,
                    signingKey: signingKey,
                    peerPath: peerPath
                )
            }
            group.addTask {
                try? await Task.sleep(nanoseconds: UInt64(max(0.2, timeout) * 1_000_000_000))
                ws.cancel(with: .goingAway, reason: nil)
                return nil
            }
            let first = await group.next() ?? nil
            group.cancelAll()
            return first
        }
    }

    private static func performE2EEExchange(
        ws: URLSessionWebSocketTask,
        targetHostId: String,
        hostPub: Curve25519.Signing.PublicKey,
        grant: String,
        signingKey: Curve25519.Signing.PrivateKey,
        peerPath: String
    ) async -> Data? {
        do {
            // 1. Generate ephemeral P-256 keypair + 32-byte random nonce and sign v2 client transcript.
            let clientEphPriv = P256.KeyAgreement.PrivateKey()
            let clientEphPubB64 = LeverPushCrypto.encodeBase64URL(clientEphPriv.publicKey.x963Representation)
            var clientNonceBytes = [UInt8](repeating: 0, count: 32)
            guard SecRandomCopyBytes(kSecRandomDefault, clientNonceBytes.count, &clientNonceBytes) == errSecSuccess else {
                return nil
            }
            let clientNonce = Data(clientNonceBytes)
            let clientNonceB64 = LeverPushCrypto.encodeBase64URL(clientNonce)
            var clientTranscript = Data()
            appendTranscriptField(&clientTranscript, "lever-web-e2ee-v2")
            appendTranscriptField(&clientTranscript, "client")
            appendTranscriptField(&clientTranscript, "grant")
            appendTranscriptField(&clientTranscript, targetHostId)
            appendTranscriptField(&clientTranscript, clientEphPubB64)
            appendTranscriptField(&clientTranscript, clientNonceB64)
            appendTranscriptField(&clientTranscript, "")
            appendTranscriptField(&clientTranscript, "")
            appendTranscriptField(&clientTranscript, "")
            appendTranscriptField(&clientTranscript, grant)
            appendTranscriptField(&clientTranscript, "")
            appendTranscriptField(&clientTranscript, "")
            let clientSig = try signingKey.signature(for: clientTranscript)

            let hello = ClientHello(
                v: 2,
                clientEphemeralPub: clientEphPubB64,
                clientNonce: clientNonceB64,
                authMode: "grant",
                grant: grant,
                signature: LeverPushCrypto.encodeBase64URL(clientSig)
            )
            let helloData = try JSONEncoder().encode(hello)
            try await ws.send(.data(encodeFrame(helloData)))

            // 2. Read ServerHello and verify Host's permanent Ed25519 full-transcript signature.
            let reader = WSFrameReader(ws: ws, maxFrameBytes: LeverPushPrefetchStore.maxBodyBytes + 64 * 1024)
            guard let shData = try await reader.readFrame() else { return nil }
            let sh = try JSONDecoder().decode(ServerHello.self, from: shData)
            guard sh.ok,
                  sh.hostId == targetHostId,
                  let spaceId = sh.spaceId, !spaceId.isEmpty,
                  let hostEphB64 = sh.hostEphemeralPub,
                  let serverNonceB64 = sh.serverNonce,
                  let srvSigB64 = sh.signature,
                  let hostEphRaw = LeverPushCrypto.decodeBase64URL(hostEphB64), hostEphRaw.count == 65,
                  let serverNonce = LeverPushCrypto.decodeBase64URL(serverNonceB64), serverNonce.count == 32,
                  let srvSig = LeverPushCrypto.decodeBase64URL(srvSigB64), srvSig.count == 64 else {
                return nil
            }
            var fullTranscript = clientTranscript
            appendTranscriptField(&fullTranscript, "server")
            appendTranscriptField(&fullTranscript, spaceId)
            appendTranscriptField(&fullTranscript, hostEphB64)
            appendTranscriptField(&fullTranscript, serverNonceB64)
            guard hostPub.isValidSignature(srvSig, for: fullTranscript) else {
                return nil
            }

            // 3. Derive c2s & s2c AES-256-GCM keys via ECDH P-256 + HKDF-SHA256(salt = SHA256(fullTranscript)).
            let hostEphPub = try P256.KeyAgreement.PublicKey(x963Representation: hostEphRaw)
            let shared = try clientEphPriv.sharedSecretFromKeyAgreement(with: hostEphPub)
            let salt = Data(SHA256.hash(data: fullTranscript))
            let c2sKey = shared.hkdfDerivedSymmetricKey(
                using: SHA256.self,
                salt: salt,
                sharedInfo: Data("lever-web-e2ee-c2s-v2".utf8),
                outputByteCount: 32
            )
            let s2cKey = shared.hkdfDerivedSymmetricKey(
                using: SHA256.self,
                salt: salt,
                sharedInfo: Data("lever-web-e2ee-s2c-v2".utf8),
                outputByteCount: 32
            )

            // 4. Send one encrypted binary-mux GET /peer/v1/... request (streamId = 1, FIN)
            //    and stream raw binary RES_HEAD + RES_BODY chunks without Base64 overhead.
            let reqHeadBytes = try JSONEncoder().encode(ReqHead(method: "GET", path: peerPath))
            let reqMux = encodeMuxFrame(type: frameReqHead, flags: flagFIN, streamId: 1, payload: reqHeadBytes)
            let sealedReq = try sealPayload(reqMux, key: c2sKey, seq: 1)
            try await ws.send(.data(encodeFrame(sealedReq)))

            var s2cSeq: UInt64 = 0
            var gotHead = false
            var body = Data()
            while true {
                guard let encFrame = try await reader.readFrame() else { return nil }
                s2cSeq += 1
                let plain = try openPayload(encFrame, key: s2cKey, expectedSeq: s2cSeq)
                guard plain.count >= 6 else { return nil }
                let typ = plain[plain.startIndex]
                let flags = plain[plain.startIndex + 1]
                let sid = (UInt32(plain[plain.startIndex + 2]) << 24)
                    | (UInt32(plain[plain.startIndex + 3]) << 16)
                    | (UInt32(plain[plain.startIndex + 4]) << 8)
                    | UInt32(plain[plain.startIndex + 5])
                let payload = plain.subdata(in: (plain.startIndex + 6)..<plain.endIndex)

                if typ == framePing || typ == framePong {
                    continue
                }
                if typ == frameGoAway {
                    return nil
                }
                guard sid == 1 else { continue }
                if typ == frameStreamRst {
                    return nil
                }
                if typ == frameResHead {
                    let head = try JSONDecoder().decode(ResHead.self, from: payload)
                    guard head.status == 200 else { return nil }
                    gotHead = true
                    if (flags & flagFIN) != 0 {
                        break
                    }
                } else if typ == frameResBody {
                    guard gotHead else { return nil }
                    if body.count + payload.count > LeverPushPrefetchStore.maxBodyBytes {
                        return nil
                    }
                    body.append(payload)
                    if (flags & flagFIN) != 0 {
                        break
                    }
                }
            }
            guard gotHead,
                  !body.isEmpty,
                  LeverPushPrefetchStore.looksLikeJSONObject(body) else {
                return nil
            }
            return body
        } catch {
            return nil
        }
    }

    private static func appendTranscriptField(_ data: inout Data, _ value: String) {
        let bytes = Data(value.utf8)
        var lenBE = UInt32(bytes.count).bigEndian
        withUnsafeBytes(of: &lenBE) { data.append(contentsOf: $0) }
        data.append(bytes)
    }

    private static func encodeMuxFrame(type: UInt8, flags: UInt8, streamId: UInt32, payload: Data) -> Data {
        var sidBE = streamId.bigEndian
        var out = Data(capacity: 6 + payload.count)
        out.append(type)
        out.append(flags)
        withUnsafeBytes(of: &sidBE) { out.append(contentsOf: $0) }
        out.append(payload)
        return out
    }

    private static func encodeFrame(_ payload: Data) -> Data {
        var lenBE = UInt32(payload.count).bigEndian
        var out = Data(capacity: 4 + payload.count)
        withUnsafeBytes(of: &lenBE) { out.append(contentsOf: $0) }
        out.append(payload)
        return out
    }

    private static func sealPayload(_ plaintext: Data, key: SymmetricKey, seq: UInt64) throws -> Data {
        var seqBE = seq.bigEndian
        let aad = withUnsafeBytes(of: &seqBE) { Data($0) }
        var nonceBytes = Data(repeating: 0, count: 4)
        nonceBytes.append(aad)
        let nonce = try AES.GCM.Nonce(data: nonceBytes)
        let sealed = try AES.GCM.seal(plaintext, using: key, nonce: nonce, authenticating: aad)
        var out = Data(capacity: 8 + sealed.ciphertext.count + sealed.tag.count)
        out.append(aad)
        out.append(sealed.ciphertext)
        out.append(sealed.tag)
        return out
    }

    private static func openPayload(_ frame: Data, key: SymmetricKey, expectedSeq: UInt64) throws -> Data {
        guard frame.count >= 8 + 16 else { throw NSError(domain: "LeverWebE2EE", code: 1) }
        var seqBE = expectedSeq.bigEndian
        let expectedAAD = withUnsafeBytes(of: &seqBE) { Data($0) }
        guard frame.prefix(8) == expectedAAD else { throw NSError(domain: "LeverWebE2EE", code: 2) }
        var nonceBytes = Data(repeating: 0, count: 4)
        nonceBytes.append(expectedAAD)
        let nonce = try AES.GCM.Nonce(data: nonceBytes)
        let ctEnd = frame.count - 16
        let box = try AES.GCM.SealedBox(nonce: nonce, ciphertext: frame[8..<ctEnd], tag: frame[ctEnd...])
        return try AES.GCM.open(box, using: key, authenticating: expectedAAD)
    }

    private final class WSFrameReader {
        private let ws: URLSessionWebSocketTask
        private let maxFrameBytes: Int
        private var buffer = Data()

        init(ws: URLSessionWebSocketTask, maxFrameBytes: Int) {
            self.ws = ws
            self.maxFrameBytes = maxFrameBytes
        }

        func readFrame() async throws -> Data? {
            while true {
                if buffer.count >= 4 {
                    let len = (UInt32(buffer[buffer.startIndex]) << 24)
                        | (UInt32(buffer[buffer.startIndex + 1]) << 16)
                        | (UInt32(buffer[buffer.startIndex + 2]) << 8)
                        | UInt32(buffer[buffer.startIndex + 3])
                    guard len > 0, Int(len) <= maxFrameBytes else { return nil }
                    let total = 4 + Int(len)
                    if buffer.count >= total {
                        let start = buffer.startIndex + 4
                        let end = buffer.startIndex + total
                        let frame = Data(buffer[start..<end])
                        buffer.removeFirst(total)
                        return frame
                    }
                }
                let message = try await ws.receive()
                switch message {
                case .data(let chunk):
                    if buffer.count + chunk.count > maxFrameBytes + 16 { return nil }
                    buffer.append(chunk)
                case .string(let text):
                    let chunk = Data(text.utf8)
                    if buffer.count + chunk.count > maxFrameBytes + 16 { return nil }
                    buffer.append(chunk)
                @unknown default:
                    return nil
                }
            }
        }
    }

    private final class PinnedWSDelegate: NSObject, URLSessionDelegate, @unchecked Sendable {
        private let tlsPin: String?

        init(tlsPin: String?) {
            self.tlsPin = tlsPin
        }

        func urlSession(
            _ session: URLSession,
            didReceive challenge: URLAuthenticationChallenge,
            completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void
        ) {
            guard challenge.protectionSpace.authenticationMethod == NSURLAuthenticationMethodServerTrust,
                  let tlsPin else {
                completionHandler(.performDefaultHandling, nil)
                return
            }
            guard let trust = challenge.protectionSpace.serverTrust,
                  let chain = SecTrustCopyCertificateChain(trust) as? [SecCertificate],
                  let leaf = chain.first else {
                completionHandler(.cancelAuthenticationChallenge, nil)
                return
            }
            let der = SecCertificateCopyData(leaf) as Data
            if LeverSPKIPinning.verifyLeafDER(der, expectedPin: tlsPin) {
                completionHandler(.useCredential, URLCredential(trust: trust))
            } else {
                completionHandler(.cancelAuthenticationChallenge, nil)
            }
        }
    }
}
