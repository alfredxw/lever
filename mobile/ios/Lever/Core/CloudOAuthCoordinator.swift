import AuthenticationServices
import CryptoKit
import Foundation
import Security
import UIKit

struct AppleNativeCredential {
    let idToken: String
    let authorizationCode: String
    let rawNonce: String
    let displayName: String?
}

struct WebOAuthCallbackResult {
    let code: String
    let state: String?
    let provider: String?
    let intent: String?
}

enum CloudOAuthError: LocalizedError {
    case missingPresentationWindow
    case missingCredential
    case invalidCallback(String)

    var errorDescription: String? {
        switch self {
        case .missingPresentationWindow:
            return L("无法打开系统登录窗口，请稍后重试", "Unable to present system sign-in sheet.")
        case .missingCredential:
            return L("未获取到有效的登录凭据", "Failed to read sign-in credentials.")
        case .invalidCallback(let message):
            return message
        }
    }
}

/// Coordinates native Sign in with Apple (ASAuthorizationAppleIDProvider) and
/// RFC 8252 system-browser OAuth (ASWebAuthenticationSession) for Lever Cloud.
@MainActor
final class CloudOAuthCoordinator: NSObject {
    static let shared = CloudOAuthCoordinator()

    private var appleContinuation: CheckedContinuation<AppleNativeCredential, Error>?
    private var appleRawNonce: String?
    private var appleController: ASAuthorizationController?
    private var webSession: ASWebAuthenticationSession?

    func signInWithApple() async throws -> AppleNativeCredential {
        let rawNonce = try Self.randomBase64URLNonce(byteCount: 32)
        let hashedNonce = Self.sha256Hex(rawNonce)

        let provider = ASAuthorizationAppleIDProvider()
        let request = provider.createRequest()
        request.requestedScopes = [.email, .fullName]
        request.nonce = hashedNonce

        return try await withCheckedThrowingContinuation { continuation in
            self.appleContinuation = continuation
            self.appleRawNonce = rawNonce

            let controller = ASAuthorizationController(authorizationRequests: [request])
            controller.delegate = self
            controller.presentationContextProvider = self
            self.appleController = controller
            controller.performRequests()
        }
    }

    func runWebOAuth(authURL: URL, callbackScheme: String = "leverdevice") async throws -> WebOAuthCallbackResult {
        try await withCheckedThrowingContinuation { continuation in
            let session = ASWebAuthenticationSession(url: authURL, callbackURLScheme: callbackScheme) { [weak self] callbackURL, error in
                Task { @MainActor in
                    self?.webSession = nil
                    if let error {
                        let nsErr = error as NSError
                        if nsErr.domain == ASWebAuthenticationSessionErrorDomain,
                           nsErr.code == ASWebAuthenticationSessionError.canceledLogin.rawValue {
                            continuation.resume(throwing: CancellationError())
                            return
                        }
                        continuation.resume(throwing: error)
                        return
                    }
                    guard let callbackURL,
                          let comps = URLComponents(url: callbackURL, resolvingAgainstBaseURL: false) else {
                        continuation.resume(throwing: CloudOAuthError.invalidCallback(L("授权回调无效", "Invalid authorization callback")))
                        return
                    }
                    let items = comps.queryItems ?? []
                    func value(_ name: String) -> String? {
                        items.first(where: { $0.name == name })?.value?.trimmingCharacters(in: .whitespacesAndNewlines)
                    }
                    if let errMsg = value("oauth_error"), !errMsg.isEmpty {
                        continuation.resume(throwing: CloudOAuthError.invalidCallback(errMsg))
                        return
                    }
                    guard let code = value("oauth_code"), !code.isEmpty else {
                        continuation.resume(throwing: CloudOAuthError.invalidCallback(L("授权回调缺少一次性授权码", "Authorization callback missing code")))
                        return
                    }
                    continuation.resume(returning: WebOAuthCallbackResult(
                        code: code,
                        state: value("state"),
                        provider: value("provider"),
                        intent: value("intent")
                    ))
                }
            }
            session.presentationContextProvider = self
            session.prefersEphemeralWebBrowserSession = false
            self.webSession = session
            if !session.start() {
                self.webSession = nil
                continuation.resume(throwing: CloudOAuthError.missingPresentationWindow)
            }
        }
    }

    private func activeAnchorWindow() -> ASPresentationAnchor {
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        for scene in scenes where scene.activationState == .foregroundActive {
            if let key = scene.windows.first(where: { $0.isKeyWindow }) {
                return key
            }
            if let first = scene.windows.first {
                return first
            }
        }
        return scenes.first?.windows.first ?? UIWindow()
    }

    private static func randomBase64URLNonce(byteCount: Int) throws -> String {
        var bytes = [UInt8](repeating: 0, count: byteCount)
        let status = SecRandomCopyBytes(kSecRandomDefault, byteCount, &bytes)
        guard status == errSecSuccess else {
            throw CloudOAuthError.missingCredential
        }
        return Data(bytes)
            .base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
    }

    private static func sha256Hex(_ input: String) -> String {
        let digest = SHA256.hash(data: Data(input.utf8))
        return digest.map { String(format: "%02x", $0) }.joined()
    }
}

extension CloudOAuthCoordinator: ASAuthorizationControllerDelegate, ASAuthorizationControllerPresentationContextProviding, ASWebAuthenticationPresentationContextProviding {
    nonisolated func presentationAnchor(for controller: ASAuthorizationController) -> ASPresentationAnchor {
        MainActor.assumeIsolated { activeAnchorWindow() }
    }

    nonisolated func presentationAnchor(for session: ASWebAuthenticationSession) -> ASPresentationAnchor {
        MainActor.assumeIsolated { activeAnchorWindow() }
    }

    nonisolated func authorizationController(controller: ASAuthorizationController, didCompleteWithAuthorization authorization: ASAuthorization) {
        Task { @MainActor in
            let cont = self.appleContinuation
            let nonce = self.appleRawNonce ?? ""
            self.appleContinuation = nil
            self.appleRawNonce = nil
            self.appleController = nil

            guard let cred = authorization.credential as? ASAuthorizationAppleIDCredential,
                  let tokenData = cred.identityToken,
                  let idToken = String(data: tokenData, encoding: .utf8),
                  !idToken.isEmpty else {
                cont?.resume(throwing: CloudOAuthError.missingCredential)
                return
            }
            let authCode = cred.authorizationCode.flatMap { String(data: $0, encoding: .utf8) } ?? ""
            var formattedName: String?
            if let fullName = cred.fullName {
                let raw = PersonNameComponentsFormatter.localizedString(from: fullName, style: .default)
                    .trimmingCharacters(in: .whitespacesAndNewlines)
                if !raw.isEmpty {
                    formattedName = raw
                }
            }
            cont?.resume(returning: AppleNativeCredential(
                idToken: idToken,
                authorizationCode: authCode,
                rawNonce: nonce,
                displayName: formattedName
            ))
        }
    }

    nonisolated func authorizationController(controller: ASAuthorizationController, didCompleteWithError error: Error) {
        Task { @MainActor in
            let cont = self.appleContinuation
            self.appleContinuation = nil
            self.appleRawNonce = nil
            self.appleController = nil

            if let authErr = error as? ASAuthorizationError, authErr.code == .canceled {
                cont?.resume(throwing: CancellationError())
                return
            }
            cont?.resume(throwing: error)
        }
    }
}
