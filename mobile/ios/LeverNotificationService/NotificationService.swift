import Foundation
import UserNotifications

final class NotificationService: UNNotificationServiceExtension, @unchecked Sendable {
    private let lock = NSLock()
    private var contentHandler: ((UNNotificationContent) -> Void)?
    private var bestAttemptContent: UNMutableNotificationContent?
    private var prefetchTask: Task<Void, Never>?
    private var delivered = false

    override func didReceive(
        _ request: UNNotificationRequest,
        withContentHandler contentHandler: @escaping (UNNotificationContent) -> Void
    ) {
        guard let content = request.content.mutableCopy() as? UNMutableNotificationContent else {
            contentHandler(request.content)
            return
        }

        var verifiedNotice: VerifiedPushNotice?
        if let payload = content.userInfo["lever"] as? String {
            verifiedNotice = LeverPushAuth.openVerifiedNotice(payload: payload)
            if let verifiedNotice {
                // Persist a zero-RTT completion receipt immediately before attempting any
                // network prefetch so timeout fallbacks and Direct LAN still know
                // this run has ended on Frame 0 when the user opens the app.
                _ = LeverPushReceiptStore.save(notice: verifiedNotice.notice)
            }
            if let notice = verifiedNotice?.notice ?? LeverPushCrypto.decryptNotice(payload: payload) {
                let mode = LeverPushCrypto.readDisplayMode()
                let showDevice = LeverPushCrypto.hasMultiplePairedHosts()
                let formatted = LeverPushCrypto.formatAlert(for: notice, displayMode: mode, showDeviceName: showDevice)
                content.title = formatted.title
                content.subtitle = formatted.subtitle
                content.body = formatted.body
                content.threadIdentifier = formatted.threadIdentifier
                content.categoryIdentifier = formatted.categoryIdentifier
                if notice.kind == "request" || notice.kind == "failure" {
                    content.interruptionLevel = .timeSensitive
                } else {
                    content.interruptionLevel = .active
                }
            }
        }

        lock.lock()
        self.contentHandler = contentHandler
        self.bestAttemptContent = content
        self.delivered = false
        lock.unlock()

        if let verifiedNotice, LeverPushPrefetcher.canPrefetch(verifiedNotice) {
            let task = Task { [weak self] in
                _ = await LeverPushPrefetcher.prefetch(verified: verifiedNotice)
                self?.finishDelivery()
            }
            lock.lock()
            if delivered {
                lock.unlock()
                task.cancel()
            } else {
                prefetchTask = task
                lock.unlock()
            }
            return
        }

        finishDelivery()
    }

    override func serviceExtensionTimeWillExpire() {
        lock.lock()
        let task = prefetchTask
        prefetchTask = nil
        lock.unlock()
        task?.cancel()
        finishDelivery()
    }

    private func finishDelivery() {
        lock.lock()
        guard !delivered, let handler = contentHandler, let content = bestAttemptContent else {
            lock.unlock()
            return
        }
        delivered = true
        contentHandler = nil
        prefetchTask = nil
        lock.unlock()
        handler(content)
    }
}
