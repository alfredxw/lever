import SwiftUI

// MARK: - Authentic Lever Desktop Provider Icons (Extracted Verbatim from web/src/components/RuntimeIcon.tsx & antigravity.svg)

struct ProviderIconView: View {
    let providerId: String?
    var providerType: String? = nil
    var pluginId: String? = nil
    var size: CGFloat = 16

    private var normalizedKind: String {
        if pluginId == "lever.dsh" { return "dsh" }
        let raw = (providerType?.isEmpty == false ? providerType! : (providerId ?? "")).lowercased()
        if raw.contains("claude") { return "claude" }
        if raw.contains("codex") || raw.contains("openai") { return "codex" }
        if raw.contains("antigravity") || raw.contains("gemini") { return "antigravity" }
        if raw == "pi" { return "pi" }
        if raw == "dsh" || raw.contains("deepseek") { return "dsh" }
        return raw
    }

    var body: some View {
        Group {
            switch normalizedKind {
            case "antigravity":
                Image("ProviderAntigravity")
                    .resizable()
                    .interpolation(.high)
                    .scaledToFit()
            case "claude":
                Image("ProviderClaude")
                    .resizable()
                    .scaledToFit()
            case "codex":
                Image("ProviderCodex")
                    .renderingMode(.template)
                    .resizable()
                    .scaledToFit()
            case "pi":
                Image("ProviderPi")
                    .renderingMode(.template)
                    .resizable()
                    .scaledToFit()
            case "dsh":
                Image("ProviderDsh")
                    .renderingMode(.template)
                    .resizable()
                    .scaledToFit()
            default:
                Image(systemName: "powerplug")
                    .font(.system(size: size * 0.82, weight: .medium))
            }
        }
        .frame(width: size, height: size)
    }
}

/// Signal-strength style Reasoning Effort icon (1..4 vertical ascending bars).
struct EffortIconView: View {
    let effort: String?
    var size: CGFloat = 13

    private var level: Int {
        switch (effort ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "none", "off": return 0
        case "minimal", "low": return 1
        case "medium", "med": return 2
        case "high": return 3
        case "xhigh", "extra_high", "extra-high", "extra high", "max", "ultra", "persistent": return 4
        default: return 2
        }
    }

    var body: some View {
        HStack(alignment: .bottom, spacing: max(1.2, size * 0.11)) {
            ForEach(1...4, id: \.self) { idx in
                let active = idx <= level
                let barHeight = size * (0.32 + CGFloat(idx) * 0.17)
                RoundedRectangle(cornerRadius: 1, style: .continuous)
                    .fill(active ? AnyShapeStyle(.primary) : AnyShapeStyle(.primary.opacity(0.24)))
                    .frame(width: max(1.8, size * 0.16), height: barHeight)
            }
        }
        .frame(height: size, alignment: .bottom)
    }
}

/// Lightning icon for Fast / Ultrafast response speeds.
struct SpeedIconView: View {
    let speed: String
    var size: CGFloat = 11

    var body: some View {
        if speed == "fast" {
            Image(systemName: "bolt.fill")
                .font(.system(size: size, weight: .semibold))
        } else if speed == "ultrafast" {
            ZStack(alignment: .leading) {
                Image(systemName: "bolt.fill")
                    .font(.system(size: size, weight: .semibold))
                    .opacity(0.4)
                    .offset(x: size * 0.38)
                Image(systemName: "bolt.fill")
                    .font(.system(size: size, weight: .semibold))
            }
            .frame(width: size * 1.35, alignment: .leading)
        }
    }
}

enum ConversationIconKind {
    case topic
    case chat
    case chatFilled

    var assetName: String {
        switch self {
        case .topic: return "IconTopic"
        case .chat: return "IconChat"
        case .chatFilled: return "IconChatFilled"
        }
    }
}

/// Desktop-aligned Lucide circular conversation icons (`MessagesCircle` for topics, `MessageCircle` for chats).
struct ConversationIconView: View {
    let kind: ConversationIconKind
    var size: CGFloat = 14

    var body: some View {
        Image(kind.assetName)
            .renderingMode(.template)
            .resizable()
            .scaledToFit()
            .frame(width: size, height: size)
    }
}

/// Official OAuth provider brand marks synced verbatim from `web/src/cloud/OAuthProviderButtons.tsx`.
struct OAuthProviderIconView: View {
    let provider: String
    var size: CGFloat = 18

    var body: some View {
        switch provider {
        case "apple":
            Image("OAuthApple")
                .renderingMode(.template)
                .resizable()
                .scaledToFit()
                .frame(width: size, height: size)
                .offset(y: -0.75)
        case "google":
            Image("OAuthGoogle")
                .renderingMode(.original)
                .resizable()
                .scaledToFit()
                .frame(width: size, height: size)
        case "github":
            Image("OAuthGitHub")
                .renderingMode(.template)
                .resizable()
                .scaledToFit()
                .frame(width: size, height: size)
        case "email":
            Image(systemName: "envelope")
                .font(.system(size: size * 0.84, weight: .medium))
                .frame(width: size, height: size)
        default:
            Image(systemName: "person.crop.circle")
                .font(.system(size: size * 0.88, weight: .medium))
                .frame(width: size, height: size)
        }
    }
}
