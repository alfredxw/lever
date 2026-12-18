import Foundation
import Observation

enum AppLanguagePreference: String, CaseIterable, Identifiable, Sendable {
    case system
    case zhCN = "zh-CN"
    case enUS = "en-US"

    var id: String { rawValue }

    var label: String {
        switch self {
        case .system: return L("跟随系统", "System")
        case .zhCN: return "简体中文"
        case .enUS: return "English"
        }
    }
}

enum AppResolvedLanguage: String, Sendable {
    case zhCN = "zh-CN"
    case enUS = "en-US"

    private static let zhLocale = Locale(identifier: "zh_CN")
    private static let enLocale = Locale(identifier: "en_US")

    var locale: Locale {
        self == .zhCN ? Self.zhLocale : Self.enLocale
    }

    var languageTag: String { rawValue }
    var isChinese: Bool { self == .zhCN }
}

@Observable
final class AppLocalization: @unchecked Sendable {
    static let shared = AppLocalization()

    static let defaultsKey = "lever.language"
    static let appGroupID = "group.app.lever.mobile"
    static let didChangeNotification = Notification.Name("app.lever.mobile.languageDidChange")

    @ObservationIgnored
    private let lock = NSLock()
    @ObservationIgnored
    private let isAppExtension: Bool = Bundle.main.bundlePath.hasSuffix(".appex")
    @ObservationIgnored
    private var _preference: AppLanguagePreference
    @ObservationIgnored
    private var _cachedSystemLanguage: AppResolvedLanguage
    @ObservationIgnored
    private var _cachedResolved: AppResolvedLanguage
    @ObservationIgnored
    private var _extensionCacheTime: TimeInterval = 0
    private var revision: Int = 0

    var preference: AppLanguagePreference {
        get {
            if Thread.isMainThread {
                _ = revision
            }
            lock.lock()
            let v = _preference
            lock.unlock()
            return v
        }
        set {
            lock.lock()
            let changed = _preference != newValue
            _preference = newValue
            if newValue == .system {
                _cachedSystemLanguage = Self.systemLanguage()
            }
            _cachedResolved = Self.resolve(newValue, system: _cachedSystemLanguage)
            lock.unlock()
            Self.persist(newValue)
            if changed {
                revision &+= 1
                NotificationCenter.default.post(name: Self.didChangeNotification, object: newValue)
            }
        }
    }

    private init() {
        let pref = Self.readStoredPreference()
        let sys = Self.systemLanguage()
        _preference = pref
        _cachedSystemLanguage = sys
        _cachedResolved = Self.resolve(pref, system: sys)
    }

    static func systemLanguage() -> AppResolvedLanguage {
        let preferred = Locale.preferredLanguages.first ?? Locale.current.identifier
        return preferred.lowercased().hasPrefix("zh") ? .zhCN : .enUS
    }

    private static func resolve(_ pref: AppLanguagePreference, system: AppResolvedLanguage) -> AppResolvedLanguage {
        switch pref {
        case .zhCN: return .zhCN
        case .enUS: return .enUS
        case .system: return system
        }
    }

    static func resolve(_ pref: AppLanguagePreference) -> AppResolvedLanguage {
        switch pref {
        case .zhCN: return .zhCN
        case .enUS: return .enUS
        case .system: return systemLanguage()
        }
    }

    var resolved: AppResolvedLanguage {
        if Thread.isMainThread {
            _ = revision
        }
        if isAppExtension {
            let now = Date().timeIntervalSinceReferenceDate
            lock.lock()
            if now - _extensionCacheTime < 2.0 {
                let cached = _cachedResolved
                lock.unlock()
                return cached
            }
            let cachedSys = _cachedSystemLanguage
            lock.unlock()
            let freshPref = Self.readStoredPreference()
            let freshSys = freshPref == .system ? Self.systemLanguage() : cachedSys
            let freshResolved = Self.resolve(freshPref, system: freshSys)
            lock.lock()
            _preference = freshPref
            _cachedSystemLanguage = freshSys
            _cachedResolved = freshResolved
            _extensionCacheTime = now
            lock.unlock()
            return freshResolved
        }
        lock.lock()
        let r = _cachedResolved
        lock.unlock()
        return r
    }

    var isChinese: Bool { resolved.isChinese }
    var locale: Locale { resolved.locale }
    var languageTag: String { resolved.languageTag }

    func refreshSystemLocaleIfNeeded() {
        let freshSys = Self.systemLanguage()
        var shouldBump = false
        lock.lock()
        _cachedSystemLanguage = freshSys
        if _preference == .system {
            let next = Self.resolve(.system, system: freshSys)
            if next != _cachedResolved {
                _cachedResolved = next
                shouldBump = true
            }
        }
        lock.unlock()
        if shouldBump {
            revision &+= 1
        }
    }

    static func readStoredPreference() -> AppLanguagePreference {
        if let group = UserDefaults(suiteName: appGroupID),
           let raw = group.string(forKey: defaultsKey),
           let pref = AppLanguagePreference(rawValue: raw) {
            return pref
        }
        if let raw = UserDefaults.standard.string(forKey: defaultsKey),
           let pref = AppLanguagePreference(rawValue: raw) {
            return pref
        }
        return .system
    }

    private static func persist(_ pref: AppLanguagePreference) {
        UserDefaults.standard.set(pref.rawValue, forKey: defaultsKey)
        if let group = UserDefaults(suiteName: appGroupID) {
            group.set(pref.rawValue, forKey: defaultsKey)
        }
    }
}

@inline(__always)
func L(_ zh: @autoclosure () -> String, _ en: @autoclosure () -> String) -> String {
    AppLocalization.shared.isChinese ? zh() : en()
}
