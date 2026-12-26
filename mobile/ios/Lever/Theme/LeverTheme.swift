import Nuke
import SwiftUI
import UIKit
import WebKit

/// Scheme A + Lever Desktop Monochrome Grayscale Foundation (Light & Dark).
/// Color lives strictly in authentic Desktop Agent avatars and restrained semantic status cues.
enum LeverTheme {
    static let canvas = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.047, green: 0.047, blue: 0.055, alpha: 1) // #0C0C0E
            : UIColor(red: 0.961, green: 0.961, blue: 0.969, alpha: 1) // #F5F5F7
    })

    static let surface = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.078, green: 0.078, blue: 0.090, alpha: 1) // #141417
            : UIColor.white
    })

    static let surfaceElevated = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.102, green: 0.102, blue: 0.118, alpha: 1) // #1A1A1E
            : UIColor(red: 0.969, green: 0.969, blue: 0.973, alpha: 1) // #F7F7F8
    })

    static let surfaceInset = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.133, green: 0.133, blue: 0.153, alpha: 1) // #222227
            : UIColor(red: 0.941, green: 0.941, blue: 0.949, alpha: 1) // #F0F0F2
    })

    static let surfacePill = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.165, green: 0.165, blue: 0.188, alpha: 1) // #2A2A30
            : UIColor(red: 0.918, green: 0.925, blue: 0.937, alpha: 1) // #EAECEF
    })

    /// Subtle translucent pill/button fill designed to sit cleanly inside Liquid Glass surfaces.
    static let glassControlFill = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor.white.withAlphaComponent(0.11)
            : UIColor.black.withAlphaComponent(0.065)
    })

    static let segmentedThumb = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.212, green: 0.212, blue: 0.243, alpha: 1) // #36363E elevated dark pill
            : UIColor.white
    })

    static let inkPrimary = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.957, green: 0.957, blue: 0.965, alpha: 1) // #F4F4F6
            : UIColor(red: 0.067, green: 0.067, blue: 0.078, alpha: 1) // #111114
    })

    static let inkSecondary = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.631, green: 0.631, blue: 0.667, alpha: 1) // #A1A1AA
            : UIColor(red: 0.322, green: 0.322, blue: 0.357, alpha: 1) // #52525B
    })

    static let inkTertiary = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.443, green: 0.443, blue: 0.478, alpha: 1) // #71717A
            : UIColor(red: 0.541, green: 0.541, blue: 0.576, alpha: 1) // #8A8A93
    })

    static let hairline = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor.white.withAlphaComponent(0.085)
            : UIColor.black.withAlphaComponent(0.075)
    })

    static let hairlineStrong = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor.white.withAlphaComponent(0.145)
            : UIColor.black.withAlphaComponent(0.135)
    })

    // Inverted monochrome user bubble: black in Light mode, white in Dark mode
    static let userBubbleBg = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.957, green: 0.957, blue: 0.965, alpha: 1) // #F4F4F6 crisp white
            : UIColor(red: 0.067, green: 0.067, blue: 0.078, alpha: 1) // #111114 deep matte black
    })

    static let userBubbleInk = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.067, green: 0.067, blue: 0.078, alpha: 1) // #111114 deep ink on white
            : UIColor.white                                           // #FFFFFF crisp white on black
    })

    static let userBubbleBorder = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor.white.withAlphaComponent(0.24) // crisp white edge in Dark mode
            : UIColor.black.withAlphaComponent(0.12) // clean matte black edge in Light mode
    })

    static let userBubbleCodeBg = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor.black.withAlphaComponent(0.08)
            : UIColor.white.withAlphaComponent(0.16)
    })

    static let userBubbleLink = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.114, green: 0.306, blue: 0.847, alpha: 1) // #1D4ED8 crisp link blue on white
            : UIColor(red: 0.376, green: 0.647, blue: 0.980, alpha: 1) // #60A5FA crisp link blue on black
    })

    static let userBubbleTableBg = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor.black.withAlphaComponent(0.035)
            : UIColor.white.withAlphaComponent(0.05)
    })

    static let userBubbleTableHeader = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor.black.withAlphaComponent(0.075)
            : UIColor.white.withAlphaComponent(0.11)
    })

    static let userBubbleTableDivider = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor.black.withAlphaComponent(0.12)
            : UIColor.white.withAlphaComponent(0.16)
    })

    static let userBubbleTableBorder = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor.black.withAlphaComponent(0.16)
            : UIColor.white.withAlphaComponent(0.22)
    })

    // Crisp iOS calibrated switch ON track so white thumb always stays clearly readable
    static let switchTint = Color(UIColor.systemGreen)

    // Restrained semantic cues
    static let unreadRed = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 1.000, green: 0.271, blue: 0.227, alpha: 1) // #FF453A
            : UIColor(red: 0.957, green: 0.247, blue: 0.247, alpha: 1) // #F43F3F
    })

    static let runningEmerald = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.204, green: 0.827, blue: 0.600, alpha: 1) // #34D399
            : UIColor(red: 0.063, green: 0.725, blue: 0.506, alpha: 1) // #10B981
    })

    static let runningEmeraldSoft = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.204, green: 0.827, blue: 0.600, alpha: 0.14)
            : UIColor(red: 0.063, green: 0.725, blue: 0.506, alpha: 0.10)
    })

    static let approvalAmber = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.984, green: 0.749, blue: 0.141, alpha: 1) // #FBBF24
            : UIColor(red: 0.851, green: 0.467, blue: 0.024, alpha: 1) // #D97706
    })

    static let approvalAmberDot = approvalAmber

    static let approvalAmberSoft = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.984, green: 0.749, blue: 0.141, alpha: 0.14)
            : UIColor(red: 0.851, green: 0.467, blue: 0.024, alpha: 0.10)
    })

    static let syncBlue = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.376, green: 0.647, blue: 0.980, alpha: 1)
            : UIColor(red: 0.145, green: 0.388, blue: 0.922, alpha: 1)
    })

    static let syncBlueSoft = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.376, green: 0.647, blue: 0.980, alpha: 0.14)
            : UIColor(red: 0.145, green: 0.388, blue: 0.922, alpha: 0.09)
    })

    static func hex(_ value: UInt32) -> Color {
        Color(
            red: Double((value >> 16) & 0xFF) / 255.0,
            green: Double((value >> 8) & 0xFF) / 255.0,
            blue: Double(value & 0xFF) / 255.0
        )
    }

    /// Dense integer type scale aligned with Web/Desktop (`web/src/index.css`).
    /// Prefer these semantic tokens over ad-hoc fractional sizes in new views.
    enum Typography {
        static let microSize: CGFloat = 11
        static let captionSize: CGFloat = 12
        static let controlSize: CGFloat = 13
        static let bodySize: CGFloat = 14
        static let readingSize: CGFloat = 15
        static let titleSize: CGFloat = 17
        static let pageTitleSize: CGFloat = 22

        static func micro(_ weight: Font.Weight = .regular) -> Font {
            .system(size: microSize, weight: weight)
        }
        static func caption(_ weight: Font.Weight = .regular) -> Font {
            .system(size: captionSize, weight: weight)
        }
        static func control(_ weight: Font.Weight = .medium) -> Font {
            .system(size: controlSize, weight: weight)
        }
        static func body(_ weight: Font.Weight = .regular) -> Font {
            .system(size: bodySize, weight: weight)
        }
        static func reading(_ weight: Font.Weight = .regular) -> Font {
            .system(size: readingSize, weight: weight)
        }
        static func mono(_ size: CGFloat = captionSize, weight: Font.Weight = .regular) -> Font {
            .system(size: size, weight: weight, design: .monospaced)
        }
    }
}

// MARK: - 1:1 Desktop Agent Avatar Palette (web/src/features/agents/avatarPalette.ts)

struct MeshSwatch {
    let base: [Color]
    let start: UnitPoint
    let end: UnitPoint
    let glowA: (Color, UnitPoint)
    let glowB: (Color, UnitPoint)
}

enum DesktopAvatarPalette {
    static let darkInk = LeverTheme.hex(0x19191C)

    static let orderedMeshKeys: [String] = [
        "gradient-prism", "gradient-coral", "gradient-citrus", "gradient-coast",
        "gradient-sunset", "gradient-jade", "gradient-glacier", "gradient-orchid",
        "gradient-pearl", "gradient-rose", "gradient-ember", "gradient-dune",
        "gradient-meadow", "gradient-lagoon", "gradient-twilight", "gradient-iris",
    ]

    static let orderedSolidKeys: [String] = [
        "white", "gray", "black", "red", "amber", "green", "blue", "violet",
        "orange", "yellow", "lime", "teal", "cyan", "indigo", "magenta", "pink",
    ]

    static var lucideChoices: [(id: String, label: String)] {
        [
            ("Bot", L("机器人", "Bot")),
            ("Sparkles", L("灵感", "Sparkles")),
            ("Code", L("代码", "Code")),
            ("Terminal", L("终端", "Terminal")),
            ("Brain", L("智能", "Brain")),
            ("Rocket", L("发布", "Rocket")),
            ("Folder", L("项目", "Project")),
            ("GitBranch", L("分支", "Branch")),
            ("Workflow", L("工作流", "Workflow")),
            ("Server", L("服务端", "Server")),
            ("Database", L("数据库", "Database")),
            ("Globe", L("网络", "Network")),
            ("ShieldCheck", L("安全", "Security")),
            ("Bug", L("调试", "Debug")),
            ("Wrench", L("工具", "Tools")),
            ("Layers", L("架构", "Architecture")),
            ("Search", L("检索", "Search")),
            ("FileCode", L("文档", "Docs")),
            ("BookOpen", L("知识库", "Knowledge")),
            ("Palette", L("设计", "Design")),
            ("Compass", L("探索", "Explore")),
            ("Zap", L("极速", "Fast")),
            ("FlaskConical", L("实验", "Lab")),
            ("Package", L("构建", "Build")),
            ("Cloud", L("云端", "Cloud")),
            ("Monitor", L("桌面", "Desktop")),
            ("Leaf", L("成长", "Growth")),
            ("MessageCircle", L("对话", "Chat")),
        ]
    }

    static let meshes: [String: MeshSwatch] = [
        "gradient-prism": MeshSwatch(
            base: [LeverTheme.hex(0xEB824E), LeverTheme.hex(0xF0A170), LeverTheme.hex(0xAA8DE7)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0x9B7BED), UnitPoint(x: 0.30, y: 0.20)),
            glowB: (LeverTheme.hex(0x6FD9AE), UnitPoint(x: 0.95, y: 0.55))
        ),
        "gradient-coral": MeshSwatch(
            base: [LeverTheme.hex(0x62DCB1), LeverTheme.hex(0x84D6AA), LeverTheme.hex(0xE393BD)],
            start: .leading, end: .trailing,
            glowA: (LeverTheme.hex(0xEC70BD), UnitPoint(x: 0.92, y: 0.30)),
            glowB: (LeverTheme.hex(0xF18E77), UnitPoint(x: 0.68, y: 0.85))
        ),
        "gradient-citrus": MeshSwatch(
            base: [LeverTheme.hex(0xF7DF78), LeverTheme.hex(0xFFD985)],
            start: .topLeading, end: .bottomTrailing,
            glowA: (LeverTheme.hex(0xBCE978), UnitPoint(x: 0.82, y: 0.10)),
            glowB: (LeverTheme.hex(0xF5A56A), UnitPoint(x: 0.55, y: 0.94))
        ),
        "gradient-coast": MeshSwatch(
            base: [LeverTheme.hex(0x6A95F1), LeverTheme.hex(0x86B4EE), LeverTheme.hex(0xC4D5B2)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0xF7D38A), UnitPoint(x: 0.54, y: 0.20)),
            glowB: (LeverTheme.hex(0x8AE5C3), UnitPoint(x: 0.94, y: 0.47))
        ),
        "gradient-sunset": MeshSwatch(
            base: [LeverTheme.hex(0xEF805F), LeverTheme.hex(0xF5A087), LeverTheme.hex(0xF3ADBD)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0xFFD48B), UnitPoint(x: 0.22, y: 0.18)),
            glowB: (LeverTheme.hex(0xEA7EAF), UnitPoint(x: 0.94, y: 0.52))
        ),
        "gradient-jade": MeshSwatch(
            base: [LeverTheme.hex(0x4BBFA4), LeverTheme.hex(0x80D8A4), LeverTheme.hex(0xB1E8A0)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0xC2ED8B), UnitPoint(x: 0.20, y: 0.13)),
            glowB: (LeverTheme.hex(0x72CBD3), UnitPoint(x: 0.96, y: 0.45))
        ),
        "gradient-glacier": MeshSwatch(
            base: [LeverTheme.hex(0x6B98F0), LeverTheme.hex(0x8EB2F3), LeverTheme.hex(0xB3D2F7)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0x92E5EF), UnitPoint(x: 0.18, y: 0.25)),
            glowB: (LeverTheme.hex(0xA9A6F4), UnitPoint(x: 0.90, y: 0.24))
        ),
        "gradient-orchid": MeshSwatch(
            base: [LeverTheme.hex(0xA07CE9), LeverTheme.hex(0xC38CE7), LeverTheme.hex(0xE5A9DA)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0xF4A4CD), UnitPoint(x: 0.91, y: 0.27)),
            glowB: (LeverTheme.hex(0xB4A1F4), UnitPoint(x: 0.14, y: 0.30))
        ),
        "gradient-pearl": MeshSwatch(
            base: [LeverTheme.hex(0xA79EB7), LeverTheme.hex(0xDFD6DF), LeverTheme.hex(0xEEF0E4)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0xF8E8D7), UnitPoint(x: 0.24, y: 0.16)),
            glowB: (LeverTheme.hex(0xB4CBD9), UnitPoint(x: 0.90, y: 0.62))
        ),
        "gradient-rose": MeshSwatch(
            base: [LeverTheme.hex(0xC46A79), LeverTheme.hex(0xED99A6), LeverTheme.hex(0xEFB5CE)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0xFFCFCE), UnitPoint(x: 0.24, y: 0.16)),
            glowB: (LeverTheme.hex(0xC879AA), UnitPoint(x: 0.94, y: 0.48))
        ),
        "gradient-ember": MeshSwatch(
            base: [LeverTheme.hex(0xAE5464), LeverTheme.hex(0xEF9062), LeverTheme.hex(0xFFB469)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0xFFD97F), UnitPoint(x: 0.76, y: 0.14)),
            glowB: (LeverTheme.hex(0xC76270), UnitPoint(x: 0.12, y: 0.68))
        ),
        "gradient-dune": MeshSwatch(
            base: [LeverTheme.hex(0xAC896E), LeverTheme.hex(0xD7B58A), LeverTheme.hex(0xEEE0BA)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0xF7DEB0), UnitPoint(x: 0.22, y: 0.20)),
            glowB: (LeverTheme.hex(0xD8B492), UnitPoint(x: 0.94, y: 0.36))
        ),
        "gradient-meadow": MeshSwatch(
            base: [LeverTheme.hex(0x77A468), LeverTheme.hex(0xB5CF80), LeverTheme.hex(0xDCE5A0)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0xE3EE98), UnitPoint(x: 0.25, y: 0.14)),
            glowB: (LeverTheme.hex(0x72B68A), UnitPoint(x: 0.92, y: 0.58))
        ),
        "gradient-lagoon": MeshSwatch(
            base: [LeverTheme.hex(0x41849C), LeverTheme.hex(0x68B9B5), LeverTheme.hex(0x9EDBCC)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0x91E9DD), UnitPoint(x: 0.30, y: 0.16)),
            glowB: (LeverTheme.hex(0x61B9C9), UnitPoint(x: 0.94, y: 0.48))
        ),
        "gradient-twilight": MeshSwatch(
            base: [LeverTheme.hex(0x6065AB), LeverTheme.hex(0x858EC9), LeverTheme.hex(0xADC4ED)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0xB2BDF9), UnitPoint(x: 0.20, y: 0.18)),
            glowB: (LeverTheme.hex(0x879FD6), UnitPoint(x: 0.94, y: 0.56))
        ),
        "gradient-iris": MeshSwatch(
            base: [LeverTheme.hex(0x8262AD), LeverTheme.hex(0xAB86D1), LeverTheme.hex(0xD7A8D6)],
            start: .bottomLeading, end: .topTrailing,
            glowA: (LeverTheme.hex(0xD7B1EF), UnitPoint(x: 0.20, y: 0.18)),
            glowB: (LeverTheme.hex(0xB780BF), UnitPoint(x: 0.94, y: 0.42))
        ),
    ]

    static let solids: [String: (bg: Color, fg: Color)] = [
        "white": (LeverTheme.hex(0xFFFFFF), darkInk),
        "gray": (LeverTheme.hex(0xA3A3A3), darkInk),
        "black": (LeverTheme.hex(0x000000), .white),
        "red": (LeverTheme.hex(0xAD3849), .white),
        "amber": (LeverTheme.hex(0xDCA753), darkInk),
        "green": (LeverTheme.hex(0x72AD87), darkInk),
        "blue": (LeverTheme.hex(0x315FA0), .white),
        "violet": (LeverTheme.hex(0xB097DF), darkInk),
        "orange": (LeverTheme.hex(0xED945D), darkInk),
        "yellow": (LeverTheme.hex(0xF2D977), darkInk),
        "lime": (LeverTheme.hex(0xAFCE78), darkInk),
        "teal": (LeverTheme.hex(0x236961), .white),
        "cyan": (LeverTheme.hex(0x78C9D8), darkInk),
        "indigo": (LeverTheme.hex(0x4E4E86), .white),
        "magenta": (LeverTheme.hex(0x973E79), .white),
        "pink": (LeverTheme.hex(0xECA2BB), darkInk),
    ]

    static func fallbackHueColor(for seed: String) -> Color {
        var hash: UInt32 = 0
        for scalar in seed.unicodeScalars {
            hash = hash &* 31 &+ scalar.value
        }
        let hue = Double(hash % 360) / 360.0
        return Color(hue: hue, saturation: 0.48, brightness: 0.82)
    }

    static func sfSymbol(forLucide name: String) -> String {
        switch name.lowercased() {
        case "bot": return "cpu"
        case "code", "code2", "codexml": return "chevron.left.forwardslash.chevron.right"
        case "terminal", "terminalsquare": return "terminal"
        case "folders", "folder", "folderopen": return "folder.fill"
        case "globe", "globe2": return "globe"
        case "server": return "server.rack"
        case "database": return "cylinder.split.1x2"
        case "sparkles", "sparkle": return "sparkles"
        case "monitor", "laptop": return "desktopcomputer"
        case "cloud": return "cloud.fill"
        case "package", "box": return "shippingbox.fill"
        case "bookopen", "book": return "book.fill"
        case "flaskconical", "flaskround": return "flask.fill"
        case "shieldcheck", "shield": return "checkmark.shield.fill"
        case "rocket": return "paperplane.fill"
        case "gamepad2", "gamepad": return "gamecontroller.fill"
        case "music": return "music.note"
        case "image": return "photo.fill"
        case "gitbranch": return "arrow.triangle.branch"
        case "workflow": return "point.3.connected.trianglepath.dotted"
        case "wrench", "hammer": return "wrench.and.screwdriver.fill"
        case "layers": return "square.3.layers.3d"
        case "leaf", "sprout": return "leaf.fill"
        case "brain", "braincircuit": return "brain.head.profile"
        case "search": return "magnifyingglass"
        case "palette", "paintbrush": return "paintpalette.fill"
        case "zap", "bolt": return "bolt.fill"
        case "compass": return "safari.fill"
        case "bug": return "ladybug.fill"
        case "filecode", "filetext": return "doc.text.fill"
        case "messagecircle": return "message.fill"
        case "messagesquare": return "bubble.left.fill"
        case "star": return "star.fill"
        case "heart": return "heart.fill"
        case "cpu": return "cpu.fill"
        default: return "sparkles"
        }
    }
}

/// Renders Agent avatars 1:1 with Lever Desktop (`preset`, `image`, `lucide`, `emoji`, `monogram`)
/// using all 16 Desktop mesh gradients and 16 solid swatches.
struct AgentAvatarView: View {
    let name: String
    let avatar: String?
    var avatarSpec: AvatarSpec? = nil
    var deviceId: String? = nil
    var store: LeverStore? = nil
    let seed: String
    var size: CGFloat = 46

    @State private var loadedImage: UIImage?
    @State private var loadedImageKey = ""

    private var effectiveSpec: AvatarSpec? {
        if let spec = avatarSpec, !spec.kind.isEmpty { return spec }
        if let legacy = avatar?.trimmingCharacters(in: .whitespacesAndNewlines), !legacy.isEmpty {
            let isEmoji = legacy.unicodeScalars.first?.properties.isEmojiPresentation == true
            return AvatarSpec(kind: isEmoji ? "emoji" : "monogram", value: legacy, color: "gradient-prism")
        }
        return nil
    }

    private var displaySpec: AvatarSpec? {
        if let spec = effectiveSpec, spec.kind == "image", let src = spec.source {
            return AvatarSpec(kind: src.kind, value: src.value, color: src.color)
        }
        return effectiveSpec
    }

    private var fallbackInitials: String {
        AvatarBaker.initials(for: name)
    }

    private var swatchColorKey: String {
        displaySpec?.color?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    }

    private var isMeshSwatch: Bool {
        DesktopAvatarPalette.meshes[swatchColorKey] != nil
    }

    private var foregroundColor: Color {
        if isMeshSwatch {
            return .white
        }
        if let solid = DesktopAvatarPalette.solids[swatchColorKey] {
            return solid.fg
        }
        return DesktopAvatarPalette.darkInk
    }

    static let sharedPixelBucket: CGFloat = 240

    private var avatarPixelBucket: CGFloat {
        max(Self.sharedPixelBucket, ceil(size * 3))
    }

    private var avatarImageRequest: ImageRequest? {
        guard let spec = effectiveSpec,
              spec.kind == "image",
              let imageId = spec.value,
              imageId.count == 64,
              let deviceId,
              let store,
              let reference = LeverMedia(space: store.activeSpace?.id, device: deviceId, kind: .avatar, id: imageId) else {
            return nil
        }
        // Normalize avatar thumbnails up to 80pt (@3x = 240px) into one shared Retina bucket so
        // Feed (48pt), Search (40pt), Drawer (34pt), Chat (26pt/56pt), Profile (68pt), and AvatarPicker (76pt)
        // all hit the same Nuke memory cache entry without re-decoding or flashing.
        return reference.request(maxPixels: avatarPixelBucket)
    }

    private var resolvedAvatarImage: UIImage? {
        let key = imageTaskKey
        guard !key.isEmpty else { return nil }
        if loadedImageKey == key, let loadedImage { return loadedImage }
        guard let request = avatarImageRequest, let store else { return nil }
        return store.media.pipeline.cache.cachedImage(for: request, caches: [.memory])?.image
    }

    var body: some View {
        let imageToDisplay = resolvedAvatarImage
        ZStack {
            if let spec = effectiveSpec, spec.kind == "preset", spec.value == "lever" {
                Image("LeverPresetLogo")
                    .resizable()
                    .scaledToFill()
            } else if let spec = effectiveSpec, spec.kind == "image", let img = imageToDisplay {
                Image(uiImage: img)
                    .resizable()
                    .scaledToFill()
            } else {
                swatchBackground
                glyphContent
            }
        }
        .frame(width: size, height: size)
        .clipShape(Circle())
        .overlay(
            Circle()
                .strokeBorder(Color.primary.opacity(0.08), lineWidth: 0.5)
        )
        .task(id: "\(imageTaskKey)|\(imageToDisplay == nil)") {
            let key = imageTaskKey
            guard !key.isEmpty, let request = avatarImageRequest, let store else {
                if loadedImage != nil {
                    loadedImage = nil
                    loadedImageKey = ""
                }
                return
            }
            if store.media.pipeline.cache.cachedImage(for: request, caches: [.memory]) != nil {
                // Already displayed on Frame 0 via `resolvedAvatarImage` without mutating @State;
                // only clear stale state from a previous avatar key if needed.
                if loadedImage != nil && loadedImageKey != key {
                    loadedImage = nil
                    loadedImageKey = ""
                }
                return
            }
            if loadedImageKey != key, loadedImage != nil {
                loadedImage = nil
                loadedImageKey = ""
            }
            let image = try? await store.media.pipeline.image(for: request)
            if !Task.isCancelled {
                loadedImage = image
                loadedImageKey = image != nil ? key : ""
            }
        }
    }

    private var imageTaskKey: String {
        guard let spec = effectiveSpec, spec.kind == "image", let value = spec.value else {
            return ""
        }
        return "\(deviceId ?? ""):\(value):\(Int(avatarPixelBucket))"
    }

    @ViewBuilder
    private var swatchBackground: some View {
        AvatarSwatchBackdrop(colorKey: swatchColorKey, seed: seed, size: size)
    }

    @ViewBuilder
    private var glyphContent: some View {
        AvatarGlyphLayer(
            spec: displaySpec,
            fallbackInitials: fallbackInitials,
            foregroundColor: foregroundColor,
            useShadow: isMeshSwatch,
            size: size
        )
    }
}

private struct AvatarSwatchBackdrop: View {
    let colorKey: String
    let seed: String
    let size: CGFloat

    var body: some View {
        if let mesh = DesktopAvatarPalette.meshes[colorKey] {
            ZStack {
                LinearGradient(colors: mesh.base, startPoint: mesh.start, endPoint: mesh.end)
                RadialGradient(
                    colors: [mesh.glowA.0, mesh.glowA.0.opacity(0)],
                    center: mesh.glowA.1,
                    startRadius: 0,
                    endRadius: size * 0.82
                )
                RadialGradient(
                    colors: [mesh.glowB.0, mesh.glowB.0.opacity(0)],
                    center: mesh.glowB.1,
                    startRadius: 0,
                    endRadius: size * 0.82
                )
            }
        } else if let solid = DesktopAvatarPalette.solids[colorKey] {
            solid.bg
        } else {
            DesktopAvatarPalette.fallbackHueColor(for: seed)
        }
    }
}

private struct AvatarGlyphLayer: View {
    let spec: AvatarSpec?
    let fallbackInitials: String
    let foregroundColor: Color
    let useShadow: Bool
    let size: CGFloat

    private var shadowColor: Color {
        useShadow ? Color(red: 35.0 / 255.0, green: 25.0 / 255.0, blue: 52.0 / 255.0, opacity: 0.72) : .clear
    }

    var body: some View {
        if let spec {
            switch spec.kind {
            case "lucide":
                Image(systemName: DesktopAvatarPalette.sfSymbol(forLucide: spec.value ?? ""))
                    .font(.system(size: size * 0.44, weight: .semibold))
                    .foregroundStyle(foregroundColor)
                    .shadow(color: shadowColor, radius: size * 0.025, x: 0, y: size * 0.01)
            case "emoji":
                let val = (spec.value?.isEmpty == false) ? spec.value! : "🤖"
                Text(val)
                    .font(.system(size: size * 0.54))
            case "monogram":
                let val = (spec.value?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false)
                    ? String(spec.value!.trimmingCharacters(in: .whitespacesAndNewlines).prefix(2))
                    : fallbackInitials
                Text(val)
                    .font(.system(size: val.count > 1 ? size * 0.38 : size * 0.46, weight: .semibold))
                    .foregroundStyle(foregroundColor)
                    .shadow(color: shadowColor, radius: size * 0.025, x: 0, y: size * 0.01)
            default:
                Text(fallbackInitials)
                    .font(.system(size: size * 0.38, weight: .semibold))
                    .foregroundStyle(foregroundColor)
                    .shadow(color: shadowColor, radius: size * 0.025, x: 0, y: size * 0.01)
            }
        } else {
            Text(fallbackInitials)
                .font(.system(size: size * 0.38, weight: .semibold))
                .foregroundStyle(foregroundColor)
                .shadow(color: shadowColor, radius: size * 0.025, x: 0, y: size * 0.01)
        }
    }
}

/// Renders an unclipped full-bleed 256x256 square PNG so baked avatars display
/// identically across Desktop, Hub Web, iOS, and Android.
@MainActor
enum AvatarBaker {
    static let bakeSize: CGFloat = 256

    static func initials(for name: String) -> String {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return "AG" }
        let parts = trimmed.split(whereSeparator: { $0.isWhitespace })
        if parts.count >= 2, let f = parts[0].first, let s = parts[1].first {
            return "\(f)\(s)".uppercased()
        }
        return String(trimmed.prefix(2)).uppercased()
    }

    static func renderPNG(source: AvatarSource, agentName: String, seed: String) -> (data: Data, image: UIImage)? {
        let colorKey = source.color?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let isMesh = DesktopAvatarPalette.meshes[colorKey] != nil
        let fg: Color = isMesh ? .white : (DesktopAvatarPalette.solids[colorKey]?.fg ?? DesktopAvatarPalette.darkInk)
        let canvas = ZStack {
            AvatarSwatchBackdrop(colorKey: colorKey, seed: seed, size: bakeSize)
            AvatarGlyphLayer(
                spec: AvatarSpec(kind: source.kind, value: source.value, color: source.color),
                fallbackInitials: initials(for: agentName),
                foregroundColor: fg,
                useShadow: isMesh,
                size: bakeSize
            )
        }
        .frame(width: bakeSize, height: bakeSize)
        .clipped()

        let renderer = ImageRenderer(content: canvas)
        renderer.scale = 1.0
        renderer.proposedSize = ProposedViewSize(width: bakeSize, height: bakeSize)
        guard let uiImage = renderer.uiImage, let data = uiImage.pngData(), !data.isEmpty else {
            return nil
        }
        return (data, uiImage)
    }

    static func resolve(
        spec: AvatarSpec?,
        agentName: String,
        previousName: String? = nil,
        deviceId: String,
        store: LeverStore
    ) async -> AvatarSpec? {
        guard let spec, !spec.kind.isEmpty else { return spec }
        let sourceToBake: AvatarSource?
        if spec.kind == "emoji" || spec.kind == "lucide" || spec.kind == "monogram" {
            sourceToBake = AvatarSource(
                kind: spec.kind,
                value: spec.value?.trimmingCharacters(in: .whitespacesAndNewlines),
                color: spec.color
            )
        } else if spec.kind == "image",
                  let src = spec.source,
                  src.kind == "monogram",
                  (src.value?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true),
                  let previousName,
                  initials(for: agentName) != initials(for: previousName) {
            sourceToBake = AvatarSource(kind: "monogram", value: "", color: src.color)
        } else {
            sourceToBake = nil
        }
        guard let sourceToBake,
              let rendered = renderPNG(
                  source: sourceToBake,
                  agentName: agentName,
                  seed: agentName.isEmpty ? "agent" : agentName
              ) else {
            return spec
        }
        do {
            let uploaded = try await store.uploadAvatarImage(deviceId: deviceId, imageData: rendered.data)
            if let imageId = uploaded.value, imageId.count == 64 {
                store.media.storeAvatar(
                    data: rendered.data,
                    image: rendered.image,
                    space: store.activeSpace?.id,
                    device: deviceId,
                    id: imageId
                )
                return AvatarSpec(kind: "image", value: imageId, color: nil, source: sourceToBake)
            }
        } catch {
            // Fall back to the unbaked spec if upload fails so saving the Agent is never blocked.
        }
        return spec
    }
}

// MARK: - Native Left-Edge & Content Interactive Pop Gesture Enabler

private final class SafePopGestureDelegate: NSObject, UIGestureRecognizerDelegate {
    weak var nav: UINavigationController?
    var isAllowed: Bool = true
    private weak var touchView: UIView?
    private var touchStartX: CGFloat = 0
    private var touchStartY: CGFloat = 0
    private var attachedStopHandler = false

    init(nav: UINavigationController) {
        self.nav = nav
        super.init()
    }

    func attachStopHandlerIfNeeded(to nav: UINavigationController) {
        guard !attachedStopHandler else { return }
        attachedStopHandler = true
        nav.interactivePopGestureRecognizer?.addTarget(self, action: #selector(handlePopBegan(_:)))
        if #available(iOS 26.0, *) {
            nav.interactiveContentPopGestureRecognizer?.addTarget(self, action: #selector(handlePopBegan(_:)))
        }
    }

    @objc private func handlePopBegan(_ recognizer: UIGestureRecognizer) {
        guard recognizer.state == .began else { return }
        if let rootView = nav?.topViewController?.view {
            stopDeceleratingScrollViews(in: rootView)
            rootView.endEditing(true)
        }
    }

    private func canPop(_ nav: UINavigationController) -> Bool {
        isAllowed && nav.viewControllers.count > 1 && nav.transitionCoordinator == nil
    }

    private func isContentPop(_ gestureRecognizer: UIGestureRecognizer, in nav: UINavigationController) -> Bool {
        if #available(iOS 26.0, *) {
            return gestureRecognizer === nav.interactiveContentPopGestureRecognizer
        }
        return false
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        guard let nav, canPop(nav) else { return false }
        touchView = touch.view
        let loc = touch.location(in: nav.view)
        touchStartX = loc.x
        touchStartY = loc.y
        if isContentPop(gestureRecognizer, in: nav),
           touchStartX >= 36,
           isInsideInteractiveControl(touch.view) {
            return false
        }
        return true
    }

    func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
        guard let nav, canPop(nav) else { return false }
        if isContentPop(gestureRecognizer, in: nav) {
            let isNearLeftEdge = touchStartX < 36
            if let pan = gestureRecognizer as? UIPanGestureRecognizer, let host = nav.view {
                let vel = pan.velocity(in: host)
                let trans = pan.translation(in: host)
                let loc = pan.location(in: host)
                let dx: CGFloat
                let dy: CGFloat
                if abs(vel.x) > 1 || abs(vel.y) > 1 {
                    dx = vel.x
                    dy = vel.y
                } else if abs(trans.x) > 0.5 || abs(trans.y) > 0.5 {
                    dx = trans.x
                    dy = trans.y
                } else {
                    dx = loc.x - touchStartX
                    dy = loc.y - touchStartY
                }
                if abs(dx) > 0.5 || abs(dy) > 0.5 {
                    let horizontalRatio: CGFloat = isNearLeftEdge ? 0.85 : 1.25
                    guard dx > 0, abs(dx) > abs(dy) * horizontalRatio else { return false }
                }
            }
            if !isNearLeftEdge && hasHorizontalScrollRoomToLeft(from: touchView) {
                return false
            }
        }
        return true
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldBeRequiredToFailBy otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        guard let nav, canPop(nav) else { return false }

        if gestureRecognizer === nav.interactivePopGestureRecognizer {
            // Left-edge swipe-back always wins over scrolling (including active deceleration).
            if #available(iOS 26.0, *),
               otherGestureRecognizer === nav.interactiveContentPopGestureRecognizer {
                return true
            }
            if let sv = otherGestureRecognizer.view as? UIScrollView,
               otherGestureRecognizer === sv.panGestureRecognizer {
                return true
            }
            return false
        }

        if isContentPop(gestureRecognizer, in: nav) {
            if otherGestureRecognizer === nav.interactivePopGestureRecognizer {
                return false
            }
            if let sv = otherGestureRecognizer.view as? UIScrollView,
               otherGestureRecognizer === sv.panGestureRecognizer {
                // Respect horizontally scrollable regions (code blocks / tables) unless starting
                // from the left edge, while letting rightward pop interrupt vertical deceleration.
                if touchStartX >= 36 && hasHorizontalScrollRoomToLeft(scrollView: sv) {
                    return false
                }
                return true
            }
            return false
        }

        return false
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldRequireFailureOf otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        guard let nav, canPop(nav) else { return false }

        if isContentPop(gestureRecognizer, in: nav) {
            if otherGestureRecognizer === nav.interactivePopGestureRecognizer {
                return true
            }
            if touchStartX >= 36,
               let sv = otherGestureRecognizer.view as? UIScrollView,
               otherGestureRecognizer === sv.panGestureRecognizer,
               hasHorizontalScrollRoomToLeft(scrollView: sv) {
                return true
            }
        }
        return false
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldRecognizeSimultaneouslyWith otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        false
    }

    private func stopDeceleratingScrollViews(in view: UIView) {
        if let sv = view as? UIScrollView, sv.isDecelerating {
            sv.setContentOffset(sv.contentOffset, animated: false)
        }
        for subview in view.subviews {
            stopDeceleratingScrollViews(in: subview)
        }
    }

    private func isInsideInteractiveControl(_ view: UIView?) -> Bool {
        var cur = view
        while let v = cur {
            if v is UISwitch || v is UISlider || v is UITextField || v is UITextView || v is WKWebView {
                return true
            }
            cur = v.superview
        }
        return false
    }

    private func hasHorizontalScrollRoomToLeft(from view: UIView?) -> Bool {
        var cur = view
        while let v = cur {
            if let sv = v as? UIScrollView, hasHorizontalScrollRoomToLeft(scrollView: sv) {
                return true
            }
            cur = v.superview
        }
        return false
    }

    private func hasHorizontalScrollRoomToLeft(scrollView sv: UIScrollView) -> Bool {
        guard sv.isScrollEnabled else { return false }
        let minOffsetX = -sv.adjustedContentInset.left
        let scrollableWidth = sv.contentSize.width - sv.bounds.width
        return scrollableWidth > 2 && sv.contentOffset.x > minOffsetX + 2
    }
}

private var safePopDelegateKey: UInt8 = 0

/// Keeps UINavigationController's native left-edge and iOS 26+ content interactive pop gestures
/// responsive at all times — including while a vertical timeline `ScrollView` is still decelerating —
/// even when `.toolbar(.hidden, for: .navigationBar)` is used for bespoke iOS headers,
/// while safely disabling the gesture at root (`viewControllers.count <= 1`) and yielding to
/// open overlay drawers (`isEnabled = false`).
struct InteractivePopEnabler: UIViewControllerRepresentable {
    var isEnabled: Bool = true

    func makeUIViewController(context: Context) -> PopEnablerController {
        let controller = PopEnablerController()
        controller.isPopAllowed = isEnabled
        return controller
    }

    func updateUIViewController(_ uiViewController: PopEnablerController, context: Context) {
        guard uiViewController.isPopAllowed != isEnabled || !uiViewController.hasAppliedCurrentNav else {
            return
        }
        uiViewController.isPopAllowed = isEnabled
        uiViewController.syncPopGesture()
    }

    final class PopEnablerController: UIViewController {
        var isPopAllowed: Bool = true
        private var lastAppliedNavId: ObjectIdentifier?
        private var lastAppliedAllowed: Bool?

        var hasAppliedCurrentNav: Bool {
            guard let nav = navigationController else { return false }
            guard lastAppliedNavId == ObjectIdentifier(nav),
                  lastAppliedAllowed == isPopAllowed,
                  let pop = nav.interactivePopGestureRecognizer,
                  pop.isEnabled == isPopAllowed,
                  pop.delegate is SafePopGestureDelegate else {
                return false
            }
            if #available(iOS 26.0, *), let contentPop = nav.interactiveContentPopGestureRecognizer {
                guard contentPop.isEnabled == isPopAllowed,
                      contentPop.delegate is SafePopGestureDelegate else {
                    return false
                }
            }
            return true
        }

        override func viewDidAppear(_ animated: Bool) {
            super.viewDidAppear(animated)
            lastAppliedNavId = nil
            lastAppliedAllowed = nil
            syncPopGesture(force: true)
        }

        override func viewWillDisappear(_ animated: Bool) {
            super.viewWillDisappear(animated)
            if !isPopAllowed {
                applyPopState(allowed: true)
            }
        }

        private var isInTopViewController: Bool {
            guard let nav = navigationController, let top = nav.topViewController else { return false }
            var cur: UIViewController? = self
            while let vc = cur {
                if vc === top { return true }
                cur = vc.parent
            }
            return false
        }

        func syncPopGesture(force: Bool = false) {
            guard force || isInTopViewController else { return }
            applyPopState(allowed: isPopAllowed)
        }

        private func applyPopState(allowed: Bool) {
            guard let nav = navigationController else { return }
            let navId = ObjectIdentifier(nav)
            let delegate: SafePopGestureDelegate
            if let existing = objc_getAssociatedObject(nav, &safePopDelegateKey) as? SafePopGestureDelegate {
                delegate = existing
            } else {
                delegate = SafePopGestureDelegate(nav: nav)
                objc_setAssociatedObject(nav, &safePopDelegateKey, delegate, .OBJC_ASSOCIATION_RETAIN_NONATOMIC)
            }
            delegate.isAllowed = allowed
            delegate.attachStopHandlerIfNeeded(to: nav)
            if nav.interactivePopGestureRecognizer?.delegate !== delegate {
                nav.interactivePopGestureRecognizer?.delegate = delegate
            }
            if nav.interactivePopGestureRecognizer?.isEnabled != allowed {
                nav.interactivePopGestureRecognizer?.isEnabled = allowed
            }
            if #available(iOS 26.0, *) {
                if nav.interactiveContentPopGestureRecognizer?.delegate !== delegate {
                    nav.interactiveContentPopGestureRecognizer?.delegate = delegate
                }
                if nav.interactiveContentPopGestureRecognizer?.isEnabled != allowed {
                    nav.interactiveContentPopGestureRecognizer?.isEnabled = allowed
                }
            }
            lastAppliedNavId = navId
            lastAppliedAllowed = allowed
        }
    }
}

struct SoftBottomScrollEdgeModifier: ViewModifier {
    func body(content: Content) -> some View {
        if #available(iOS 26.0, *) {
            content.scrollEdgeEffectStyle(.soft, for: .bottom)
        } else {
            content
        }
    }
}

@MainActor
func dismissKeyboard() {
    UIApplication.shared.sendAction(
        #selector(UIResponder.resignFirstResponder),
        to: nil,
        from: nil,
        for: nil
    )
}

@MainActor
enum Haptics {
    private static let softGenerator = UIImpactFeedbackGenerator(style: .soft)
    private static let lightGenerator = UIImpactFeedbackGenerator(style: .light)
    private static let mediumGenerator = UIImpactFeedbackGenerator(style: .medium)
    private static let rigidGenerator = UIImpactFeedbackGenerator(style: .rigid)
    private static let notificationGenerator = UINotificationFeedbackGenerator()

    static func light() {
        lightGenerator.impactOccurred()
    }

    static func medium() {
        mediumGenerator.impactOccurred()
    }

    static func success() {
        notificationGenerator.notificationOccurred(.success)
    }

    static func error() {
        notificationGenerator.notificationOccurred(.error)
    }

    /// Pre-warms Taptic Engine on touch-down so threshold haptics fire with zero frame hitch at 120Hz.
    static func prepareSwipe() {
        softGenerator.prepare()
        rigidGenerator.prepare()
    }

    static func swipeThreshold() {
        softGenerator.impactOccurred(intensity: 0.72)
        softGenerator.prepare()
    }

    static func swipeFullArm() {
        rigidGenerator.impactOccurred(intensity: 0.85)
        rigidGenerator.prepare()
    }

    static func swipeFullDisarm() {
        softGenerator.impactOccurred(intensity: 0.48)
        softGenerator.prepare()
    }
}
