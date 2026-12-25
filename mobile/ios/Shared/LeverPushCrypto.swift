import CryptoKit
import Foundation
import Security

/// Decrypted push payload matching `internal/remoteproto.PushNotice`.
/// Used by both the main app and the Notification Service Extension without linking LeverCore.
struct DecryptedPushNotice: Codable, Sendable, Equatable {
    let hubId: String
    let spaceId: String
    let deviceId: String
    let chatId: String?
    let sessionId: String?
    let runId: String?
    let requestId: String?
    let requestKind: String?
    let allowOptionId: String?
    let denyOptionId: String?
    let kind: String
    let subKind: String?
    let noticeId: String?
    let deviceName: String?
    let agentId: String?
    let agentName: String?
    let sessionTitle: String?
    let summary: String?
}

enum PushDisplayMode: String, CaseIterable, Identifiable, Sendable {
    case detailed
    case hidden

    var id: String { rawValue }

    var label: String {
        switch self {
        case .detailed: L("详细摘要", "Detailed")
        case .hidden: L("隐私隐藏", "Private")
        }
    }
}

enum LeverPushCrypto {
    private static let keychainService = "app.lever.mobile.credentials"
    static let pushPrefAccount = "push-controller-v1"
    static let pairedAccountsAccount = "paired-controller-v1"
    private static let displayModeAccount = "push-display-mode-v1"
    private static let aad = Data("lever-push-v1".utf8)

    struct StoredPushPref: Decodable {
        let deviceId: String?
        let token: String?
        let key: Data?
    }

    private struct StoredPairedHubRef: Decodable {
        let id: String?
    }

    private struct StoredPairedMembershipRef: Decodable {
        let hub: StoredPairedHubRef?
    }

    private struct StoredPairedPeerRef: Decodable {
        let membership: StoredPairedMembershipRef?
    }

    private struct StoredPairedAccountsRef: Decodable {
        let membership: StoredPairedMembershipRef?
        let peers: [StoredPairedPeerRef]?
    }

    static func hasMultiplePairedHosts() -> Bool {
        guard let json = readKeychainString(account: pairedAccountsAccount) else {
            return false
        }
        return hasMultiplePairedHosts(accountsJSON: json)
    }

    static func hasMultiplePairedHosts(accountsJSON: String) -> Bool {
        guard let data = accountsJSON.data(using: .utf8),
              let accounts = try? JSONDecoder().decode(StoredPairedAccountsRef.self, from: data) else {
            return false
        }
        var hubIDs = Set<String>()
        if let id = accounts.membership?.hub?.id?.trimmingCharacters(in: .whitespacesAndNewlines), !id.isEmpty {
            hubIDs.insert(id)
        }
        for peer in accounts.peers ?? [] {
            if let id = peer.membership?.hub?.id?.trimmingCharacters(in: .whitespacesAndNewlines), !id.isEmpty {
                hubIDs.insert(id)
            }
        }
        return hubIDs.count > 1
    }

    static func readDisplayMode() -> PushDisplayMode {
        guard let raw = readKeychainString(account: displayModeAccount),
              let mode = PushDisplayMode(rawValue: raw) else {
            return .detailed
        }
        return mode
    }

    static func writeDisplayMode(_ mode: PushDisplayMode) {
        writeKeychainString(account: displayModeAccount, value: mode.rawValue)
    }

    static func decryptNotice(payload: String) -> DecryptedPushNotice? {
        guard let key = readSealKey(), key.count == 32 else { return nil }
        return decryptNotice(payload: payload, key: key)
    }

    static func decryptNotice(payload: String, key: Data) -> DecryptedPushNotice? {
        guard key.count == 32, let raw = decodeBase64URL(payload), raw.count >= 28 else {
            return nil
        }
        do {
            let box = try AES.GCM.SealedBox(combined: raw)
            let plaintext = try AES.GCM.open(box, using: SymmetricKey(data: key), authenticating: aad)
            return try JSONDecoder().decode(DecryptedPushNotice.self, from: plaintext)
        } catch {
            return nil
        }
    }

    struct FormattedAlert {
        let title: String
        let subtitle: String
        let body: String
        let threadIdentifier: String
        let categoryIdentifier: String
    }

    static func formatAlert(
        for notice: DecryptedPushNotice,
        displayMode: PushDisplayMode,
        showDeviceName: Bool = false
    ) -> FormattedAlert {
        let category: String
        let fallbackBody: String
        switch notice.kind {
        case "request":
            category = notice.requestKind == "question" ? "LEVER_REQUEST" : "LEVER_APPROVAL"
            fallbackBody = L("有请求等待你处理", "A request needs your attention")
        case "failure":
            category = "LEVER_FAILURE"
            fallbackBody = notice.subKind == "script_notice"
                ? L("收到一条告警通知", "Alert received")
                : L("有执行需要你查看", "A run needs your review")
        case "test":
            category = "LEVER_TEST"
            fallbackBody = L("Lever 推送通道连接正常", "Lever push channel is working")
        default:
            if notice.subKind == "script_notice" {
                category = "LEVER_NOTICE"
                fallbackBody = L("收到一条会话提醒", "Session alert received")
            } else {
                category = "LEVER_RESULT"
                fallbackBody = L("有新的执行结果", "New response ready")
            }
        }

        let threadScope = notice.agentId ?? notice.chatId ?? notice.kind
        let threadId = "lever.\(notice.deviceId).\(threadScope)"

        if displayMode == .hidden {
            return FormattedAlert(
                title: "Lever",
                subtitle: "",
                body: fallbackBody,
                threadIdentifier: threadId,
                categoryIdentifier: category
            )
        }

        if notice.kind == "test" {
            return FormattedAlert(
                title: L("Lever · 测试通知", "Lever · Test Notification"),
                subtitle: notice.deviceName ?? "",
                body: notice.summary?.isEmpty == false ? notice.summary! : L("APNs 推送链路工作正常", "APNs push delivery is working"),
                threadIdentifier: "lever.test",
                categoryIdentifier: category
            )
        }

        let agent = notice.agentName?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let device = notice.deviceName?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let isTopic = !(notice.sessionId?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true)
        let session = notice.sessionTitle?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let summary = notice.summary?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""

        let title: String
        if !agent.isEmpty {
            title = (showDeviceName && !device.isEmpty) ? "\(agent) · \(device)" : agent
        } else if !device.isEmpty {
            title = "Lever · \(device)"
        } else {
            title = "Lever"
        }

        let subtitle: String
        if !session.isEmpty {
            subtitle = session
        } else if isTopic {
            subtitle = L("话题", "Topic")
        } else {
            subtitle = ""
        }

        let body = !summary.isEmpty ? summary : fallbackBody
        return FormattedAlert(
            title: title,
            subtitle: subtitle,
            body: body,
            threadIdentifier: threadId,
            categoryIdentifier: category
        )
    }

    private static func readSealKey() -> Data? {
        guard let json = readKeychainString(account: pushPrefAccount),
              let data = json.data(using: .utf8),
              let pref = try? JSONDecoder().decode(StoredPushPref.self, from: data) else {
            return nil
        }
        return pref.key
    }

    static func decodeBase64URL(_ input: String) -> Data? {
        var b64 = input
            .replacingOccurrences(of: "-", with: "+")
            .replacingOccurrences(of: "_", with: "/")
        let rem = b64.count % 4
        if rem == 1 {
            return nil
        }
        if rem > 0 {
            b64 += String(repeating: "=", count: 4 - rem)
        }
        return Data(base64Encoded: b64)
    }

    static func encodeBase64URL(_ data: Data) -> String {
        data.base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
    }

    static func readKeychainString(account: String) -> String? {
        let query: [CFString: Any] = [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: keychainService,
            kSecAttrAccount: account,
            kSecReturnData: true,
            kSecMatchLimit: kSecMatchLimitOne,
        ]
        var result: AnyObject?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        guard status == errSecSuccess, let data = result as? Data else {
            return nil
        }
        return String(data: data, encoding: .utf8)
    }

    private static func writeKeychainString(account: String, value: String) {
        guard let data = value.data(using: .utf8) else { return }
        let query: [CFString: Any] = [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: keychainService,
            kSecAttrAccount: account,
        ]
        let attributes: [CFString: Any] = [
            kSecValueData: data,
            kSecAttrAccessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]
        if SecItemUpdate(query as CFDictionary, attributes as CFDictionary) == errSecSuccess {
            return
        }
        var addQuery = query
        for (k, v) in attributes {
            addQuery[k] = v
        }
        _ = SecItemAdd(addQuery as CFDictionary, nil)
    }
}
