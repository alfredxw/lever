import Foundation
import Security

/// Tri-state secret lookup distinguishing definite missing entries from
/// transient OS Keychain unavailability (such as `errSecInteractionNotAllowed`
/// before first device unlock).
enum SecretReadResult: Equatable, Sendable {
    case found(String)
    case notFound
    case unavailable(OSStatus)
}

/// Thread-safe iOS Keychain store scoped to Lever's private application keychain.
final class KeychainStore: @unchecked Sendable {
    static let shared = KeychainStore()

    private let service = "app.lever.mobile.credentials"
    private let lock = NSLock()
    /// In-memory read-through cache for this process's private Keychain items.
    /// Extensions only read these keys; all mutations flow through this singleton.
    /// Definite not-found (`errSecItemNotFound`) is cached as `.some(nil)`, whereas
    /// transient errors (e.g. `errSecInteractionNotAllowed`) are never cached.
    private var cache: [String: String?] = [:]
    #if targetEnvironment(simulator)
    private let simFallbackURL: URL = {
        let dir = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first
            ?? FileManager.default.temporaryDirectory
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir.appendingPathComponent("lever-sim-keychain.json")
    }()
    #endif

    private init() {}

    func read(_ key: String) -> SecretReadResult {
        lock.lock()
        defer { lock.unlock() }

        if let cached = cache[key] {
            if let value = cached {
                return .found(value)
            }
            return .notFound
        }

        let query: [CFString: Any] = [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: service,
            kSecAttrAccount: key,
            kSecReturnData: true,
            kSecMatchLimit: kSecMatchLimitOne,
        ]
        var result: AnyObject?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        if status == errSecSuccess, let data = result as? Data {
            guard let value = String(data: data, encoding: .utf8) else {
                return .unavailable(errSecDecode)
            }
            cache[key] = value
            return .found(value)
        }
        if status == errSecItemNotFound {
            cache[key] = .some(nil)
            return .notFound
        }
        #if targetEnvironment(simulator)
        if status == errSecMissingEntitlement {
            if let value = loadSimFallback()[key] {
                cache[key] = value
                return .found(value)
            }
            cache[key] = .some(nil)
            return .notFound
        }
        #endif
        return .unavailable(status)
    }

    func get(_ key: String) -> String? {
        if case .found(let value) = read(key) {
            return value
        }
        return nil
    }

    @discardableResult
    func set(_ key: String, value: String) -> Bool {
        lock.lock()
        defer { lock.unlock() }

        guard let data = value.data(using: .utf8) else { return false }
        let query: [CFString: Any] = [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: service,
            kSecAttrAccount: key,
        ]
        let attributes: [CFString: Any] = [
            kSecValueData: data,
            kSecAttrAccessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]
        let updateStatus = SecItemUpdate(query as CFDictionary, attributes as CFDictionary)
        if updateStatus == errSecSuccess {
            cache[key] = value
            return true
        }
        var addQuery = query
        for (k, v) in attributes {
            addQuery[k] = v
        }
        let addStatus = SecItemAdd(addQuery as CFDictionary, nil)
        if addStatus == errSecSuccess {
            cache[key] = value
            return true
        }
        #if targetEnvironment(simulator)
        if addStatus == errSecMissingEntitlement {
            var map = loadSimFallback()
            map[key] = value
            if saveSimFallback(map) {
                cache[key] = value
                return true
            }
            return false
        }
        #endif
        return false
    }

    @discardableResult
    func delete(_ key: String) -> Bool {
        lock.lock()
        defer { lock.unlock() }

        let query: [CFString: Any] = [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: service,
            kSecAttrAccount: key,
        ]
        let status = SecItemDelete(query as CFDictionary)
        if status == errSecSuccess || status == errSecItemNotFound {
            cache[key] = .some(nil)
            return true
        }
        #if targetEnvironment(simulator)
        if status == errSecMissingEntitlement {
            var map = loadSimFallback()
            map.removeValue(forKey: key)
            if saveSimFallback(map) {
                cache[key] = .some(nil)
                return true
            }
            return false
        }
        #endif
        return false
    }

    /// Explicitly wipes all Lever keychain credentials in this service namespace.
    /// Must only be invoked after explicit user confirmation on credential recovery.
    @discardableResult
    func resetAll() -> Bool {
        lock.lock()
        defer { lock.unlock() }

        let query: [CFString: Any] = [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: service,
        ]
        let status = SecItemDelete(query as CFDictionary)
        cache.removeAll()
        if status == errSecSuccess || status == errSecItemNotFound {
            return true
        }
        #if targetEnvironment(simulator)
        if status == errSecMissingEntitlement {
            try? FileManager.default.removeItem(at: simFallbackURL)
            return true
        }
        #endif
        return false
    }

    #if targetEnvironment(simulator)
    private func loadSimFallback() -> [String: String] {
        guard let data = try? Data(contentsOf: simFallbackURL),
              let map = try? JSONDecoder().decode([String: String].self, from: data) else {
            return [:]
        }
        return map
    }

    private func saveSimFallback(_ map: [String: String]) -> Bool {
        guard let data = try? JSONEncoder().encode(map) else { return false }
        do {
            try data.write(to: simFallbackURL, options: .atomic)
            try? FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: simFallbackURL.path)
            return true
        } catch {
            return false
        }
    }
    #endif
}
