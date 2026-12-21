import ActivityKit
import AppIntents
import Foundation

/// Process-local hook registered by the main app to notify Cloud/Host when a Live
/// Activity is dismissed from the lock screen / Dynamic Island button.
enum LeverLiveActivityHooks {
    nonisolated(unsafe) static var onDismissActivities: (@Sendable ([(id: String, scope: String)]) async -> Void)?
    nonisolated(unsafe) static var onAnswerApproval: (@Sendable (String, String, String, String, Bool, String?) async -> Void)?
}

struct LeverActivityAttributes: ActivityAttributes, Hashable {
    struct ContentState: Codable, Hashable {
        enum Phase: String, Codable, Hashable {
            case running, waitingUser, completed, failed
        }

        let phase: Phase
        let runningCount: Int
        let waitingCount: Int
        let completedCount: Int
        let failedCount: Int
        var startedAt: Int64? = nil
        var focusAgent: String? = nil
        var focusTitle: String? = nil
        var focusDevice: String? = nil
        var focusChat: String? = nil
        var focusAgentId: String? = nil
        var focusTopic: String? = nil
        var focusRequestId: String? = nil
        var focusRequestKind: String? = nil
        var focusSessionId: String? = nil
        var focusAllowOptionId: String? = nil
        var focusDenyOptionId: String? = nil

        var ended: Bool { phase == .completed || phase == .failed }
        var activeCount: Int { max(0, runningCount) + max(0, waitingCount) }

        var startedDate: Date? {
            guard let startedAt, startedAt > 0 else { return nil }
            return Date(timeIntervalSince1970: TimeInterval(startedAt))
        }

        func aggregateEquals(_ other: ContentState) -> Bool {
            phase == other.phase
                && runningCount == other.runningCount
                && waitingCount == other.waitingCount
                && completedCount == other.completedCount
                && failedCount == other.failedCount
        }

        var compactBadgeText: String {
            switch phase {
            case .waitingUser:
                return L("\(max(1, waitingCount)) 待处理", "\(max(1, waitingCount)) Waiting")
            case .running:
                return L("\(max(1, runningCount)) 运行", "\(max(1, runningCount)) Active")
            case .completed:
                return L("已完成", "Done")
            case .failed:
                return L("异常", "Error")
            }
        }

        var headline: String {
            switch phase {
            case .waitingUser:
                let w = max(1, waitingCount)
                if runningCount > 0 {
                    return L("\(w) 项待处理 · \(runningCount) 运行", "\(w) waiting · \(runningCount) running")
                }
                return L("\(w) 项等待处理", w == 1 ? "1 item waiting" : "\(w) items waiting")
            case .running:
                let r = max(1, runningCount)
                if completedCount > 0 {
                    return L("\(r) 运行 · \(completedCount) 已完成", "\(r) running · \(completedCount) done")
                }
                return L("\(r) 个任务运行中", r == 1 ? "1 task running" : "\(r) tasks running")
            case .completed:
                return completedCount > 1
                    ? L("\(completedCount) 个任务已完成", "\(completedCount) tasks completed")
                    : L("任务已完成", "Task completed")
            case .failed:
                return failedCount > 1
                    ? L("\(failedCount) 个任务异常", "\(failedCount) tasks failed")
                    : L("执行已停止", "Execution stopped")
            }
        }

        var focusHeadline: String {
            if let agent = focusAgent, !agent.isEmpty {
                return agent
            }
            switch phase {
            case .waitingUser: return L("等待你确认", "Needs your attention")
            case .running: return L("Lever 后台运行中", "Running in background")
            case .completed: return L("任务已完成", "Task completed")
            case .failed: return L("执行需要查看", "Needs review")
            }
        }

        var focusSubtitle: String {
            if let title = focusTitle, !title.isEmpty {
                return title
            }
            switch phase {
            case .waitingUser: return L("点击前往审批或回答", "Tap to approve or respond")
            case .running:
                if completedCount > 0 {
                    return L(
                        "已有 \(completedCount) 个任务完成，点击查看进度",
                        completedCount == 1 ? "1 task done · Tap for progress" : "\(completedCount) tasks done · Tap for progress"
                    )
                }
                return L("点击查看最新对话进度", "Tap to view latest progress")
            case .completed: return L("点击查看回复结果", "Tap to view response")
            case .failed: return L("点击查看失败或中断详情", "Tap to view error details")
            }
        }

        func destination(space: String) -> URL? {
            var link = URLComponents()
            link.scheme = "leverdevice"
            link.host = "open"
            var items: [URLQueryItem] = []
            if !space.isEmpty {
                items.append(URLQueryItem(name: "space", value: space))
            }
            if let device = focusDevice, !device.isEmpty,
               let chat = focusChat, !chat.isEmpty,
               let agentId = focusAgentId, !agentId.isEmpty {
                items.append(URLQueryItem(name: "device", value: device))
                items.append(URLQueryItem(name: "agent", value: agentId))
                items.append(URLQueryItem(name: "chat", value: chat))
                if let topic = focusTopic, !topic.isEmpty {
                    items.append(URLQueryItem(name: "topic", value: topic))
                }
            } else {
                let focusKind = (phase == .waitingUser || phase == .failed) ? "attention" : "active"
                items.append(URLQueryItem(name: "focus", value: focusKind))
                if space.hasPrefix("direct:") {
                    let hostId = String(space.dropFirst("direct:".count))
                    if !hostId.isEmpty {
                        items.append(URLQueryItem(name: "device", value: hostId))
                    }
                }
            }
            link.queryItems = items
            return link.url
        }

        func overviewDestination(space: String) -> URL? {
            var link = URLComponents()
            link.scheme = "leverdevice"
            link.host = "open"
            var items: [URLQueryItem] = [URLQueryItem(name: "tab", value: "chats")]
            if !space.isEmpty {
                items.append(URLQueryItem(name: "space", value: space))
            }
            link.queryItems = items
            return link.url
        }
    }

    /// Opaque scope tag: "cloud" (or "cloud:<accountId>") for Lever Cloud-aggregated
    /// activities, or "direct:<hostId>" for direct LAN host activities.
    let space: String
}

/// Immediately dismisses the current Lever Live Activity locally and notifies
/// Cloud/Host in the background so future Push-to-Start waves are never blocked.
struct DismissLeverLiveActivityIntent: LiveActivityIntent {
    static var title: LocalizedStringResource = "Dismiss Live Activity"
    static var description = IntentDescription("Immediately dismiss the Lever Live Activity from the Dynamic Island and Lock Screen")

    func perform() async throws -> some IntentResult {
        let existing = Activity<LeverActivityAttributes>.activities
        let dismissed = existing.map { (id: $0.id, scope: $0.attributes.space) }
        for activity in existing {
            await activity.end(nil, dismissalPolicy: .immediate)
        }
        if !dismissed.isEmpty {
            await LeverLiveActivityHooks.onDismissActivities?(dismissed)
        }
        return .result()
    }
}

/// Directly allows or denies a pending approval card from the Lock Screen or
/// Dynamic Island without unlocking into the app.
struct AnswerLeverApprovalIntent: LiveActivityIntent {
    static var title: LocalizedStringResource = "Approve Pending Request"
    static var description = IntentDescription("Allow or deny a pending Lever approval directly from the Lock Screen or Dynamic Island")
    static var isDiscoverable: Bool = false

    @Parameter(title: "Device") var deviceId: String
    @Parameter(title: "Chat") var chatId: String
    @Parameter(title: "Session") var sessionId: String
    @Parameter(title: "Request") var requestId: String
    @Parameter(title: "Allow") var allow: Bool
    @Parameter(title: "Option") var optionId: String?

    init() {}

    init(deviceId: String, chatId: String, sessionId: String, requestId: String, allow: Bool, optionId: String?) {
        self.deviceId = deviceId
        self.chatId = chatId
        self.sessionId = sessionId
        self.requestId = requestId
        self.allow = allow
        self.optionId = optionId
    }

    func perform() async throws -> some IntentResult {
        guard !deviceId.isEmpty, !chatId.isEmpty, !requestId.isEmpty else {
            return .result()
        }
        await LeverLiveActivityHooks.onAnswerApproval?(deviceId, chatId, sessionId, requestId, allow, optionId)
        return .result()
    }
}
