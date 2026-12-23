import Observation
import SwiftUI

// MARK: - Apple Native Liquid Glass Containers & Buttons (iOS 26+ Native, iOS 18 Fallback)

private struct LiquidGlassSolidCardButtonsKey: EnvironmentKey {
    static let defaultValue: Bool = false
}

extension EnvironmentValues {
    /// Forces `LiquidGlassGroup`, `LiquidGlassCapsuleButton`, and `LiquidGlassProminentButton`
    /// onto rigid capsule surfaces instead of live iOS 26+ `UIGlassEffect` platters.
    /// Required inside swipe-rotated cards where iOS 26+ Liquid Glass computes rotated screen-space
    /// bounding boxes, causing buttons to inflate, merge, and flicker.
    var leverUseSolidCardButtons: Bool {
        get { self[LiquidGlassSolidCardButtonsKey.self] }
        set { self[LiquidGlassSolidCardButtonsKey.self] = newValue }
    }
}

private struct RigidCardActionButtonStyle: ButtonStyle {
    let pressedOpacity: Double

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .opacity(configuration.isPressed ? pressedOpacity : 1.0)
            .animation(.easeOut(duration: 0.12), value: configuration.isPressed)
    }
}

struct LiquidGlassGroup<Content: View>: View {
    @Environment(\.leverUseSolidCardButtons) private var useSolidCardButtons
    var spacing: CGFloat = 8
    @ViewBuilder let content: () -> Content

    var body: some View {
        if #available(iOS 26.0, *), !useSolidCardButtons {
            GlassEffectContainer(spacing: spacing) {
                content()
            }
        } else {
            content()
        }
    }
}

enum LiquidGlassButtonSize {
    case xs
    case sm
    case md

    var fontSize: CGFloat {
        switch self {
        case .xs: 12
        case .sm: 13
        case .md: 14.5
        }
    }

    var iconSize: CGFloat {
        switch self {
        case .xs: 11
        case .sm: 12.5
        case .md: 14
        }
    }

    var horizontalPadding: CGFloat {
        switch self {
        case .xs: 8
        case .sm: 11
        case .md: 15
        }
    }

    var verticalPadding: CGFloat {
        switch self {
        case .xs: 4.5
        case .sm: 6.5
        case .md: 9
        }
    }

    var fallbackHeight: CGFloat {
        switch self {
        case .xs: 28
        case .sm: 33
        case .md: 40
        }
    }
}

/// Circular Apple Liquid Glass icon button for headers, cards, and floating toolbars.
struct LiquidGlassIconButton: View {
    let systemImage: String
    var accessibilityLabel: String
    var size: CGFloat = 36
    var iconSize: CGFloat? = nil
    var weight: Font.Weight = .semibold
    var foreground: Color = LeverTheme.inkPrimary
    var activeTint: Color? = nil
    var badgeDotColor: Color? = nil
    var isLoading: Bool = false
    let action: () -> Void

    var body: some View {
        Button {
            Haptics.light()
            action()
        } label: {
            iconBody
        }
        .buttonStyle(.plain)
        .accessibilityLabel(accessibilityLabel)
    }

    @ViewBuilder
    private var iconBody: some View {
        let glyph = Group {
            if isLoading {
                ProgressView()
                    .controlSize(.small)
                    .tint(activeTint != nil ? LeverTheme.canvas : foreground)
            } else {
                Image(systemName: systemImage)
                    .font(.system(size: iconSize ?? (size * 0.41), weight: weight))
                    .foregroundStyle(activeTint != nil ? LeverTheme.canvas : foreground)
            }
        }
        .frame(width: size, height: size)
        .contentShape(Circle())

        if #available(iOS 26.0, *) {
            // Keep the badge dot inside `.glassEffect`'s content pass so `GlassEffectContainer`
            // does not composite the circular glass surface above the badge.
            let badgedGlyph = glyph.overlay(alignment: .topTrailing) {
                badgeDot(withCanvasRing: false)
            }
            if let activeTint {
                badgedGlyph.glassEffect(.regular.tint(activeTint).interactive(), in: Circle())
            } else {
                badgedGlyph.glassEffect(.regular.interactive(), in: Circle())
            }
        } else {
            glyph
                .background(activeTint ?? LeverTheme.surfaceInset, in: Circle())
                .overlay(
                    Circle()
                        .strokeBorder(activeTint != nil ? Color.clear : LeverTheme.hairline, lineWidth: 0.5)
                )
                .overlay(alignment: .topTrailing) {
                    badgeDot(withCanvasRing: true)
                }
        }
    }

    @ViewBuilder
    private func badgeDot(withCanvasRing: Bool) -> some View {
        if let badgeDotColor {
            Circle()
                .fill(badgeDotColor)
                .frame(width: 8, height: 8)
                .overlay {
                    if withCanvasRing {
                        Circle().strokeBorder(LeverTheme.canvas, lineWidth: 1.5)
                    }
                }
                .offset(x: -1.5, y: 1.5)
                .allowsHitTesting(false)
        }
    }
}

/// Circular Apple Liquid Glass icon face for top-right device filter menus,
/// matching `LiquidGlassIconButton` and the Chats header toggle button.
struct LiquidGlassDeviceFilterLabel: View {
    let isFiltered: Bool
    var size: CGFloat = 36
    var legacySize: CGFloat? = nil
    var useGlassChrome: Bool = true

    var body: some View {
        if useGlassChrome {
            if #available(iOS 26.0, *) {
                let effect: Glass = isFiltered
                    ? .regular.tint(LeverTheme.inkPrimary).interactive()
                    : .regular.interactive()
                Image(systemName: "line.3.horizontal.decrease")
                    .font(.system(size: size * 0.40, weight: .semibold))
                    .foregroundStyle(isFiltered ? LeverTheme.canvas : LeverTheme.inkPrimary)
                    .frame(width: size, height: size)
                    .contentShape(Circle())
                    .glassEffect(effect, in: Circle())
            } else {
                let dim = legacySize ?? size
                Image(systemName: "line.3.horizontal.decrease")
                    .font(.system(size: dim * 0.40, weight: .semibold))
                    .foregroundStyle(isFiltered ? LeverTheme.canvas : LeverTheme.inkPrimary)
                    .frame(width: dim, height: dim)
                    .background(isFiltered ? LeverTheme.inkPrimary : LeverTheme.surfaceInset, in: Circle())
                    .overlay(
                        Circle()
                            .strokeBorder(isFiltered ? Color.clear : LeverTheme.hairline, lineWidth: 0.5)
                    )
                    .contentShape(Circle())
            }
        } else {
            Image(systemName: isFiltered ? "line.3.horizontal.decrease.circle.fill" : "line.3.horizontal.decrease.circle")
                .font(.system(size: 17, weight: .medium))
                .foregroundStyle(isFiltered ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
        }
    }
}

/// Unified top-right Liquid Glass single-device filter menu shared by Works, Automations,
/// Search overlays, Usage overview, and Reorder sheets.
struct LiquidGlassDeviceFilterMenu: View {
    let hosts: [DeviceInfo]
    @Binding var selectedDeviceId: String?
    var size: CGFloat = 36
    var legacySize: CGFloat? = nil
    var useGlassChrome: Bool = true
    var badgeCount: (String) -> Int = { _ in 0 }
    var badgeLabel: (Int) -> String = { L("\($0) 未读", "\($0) unread") }
    var onSelect: (String?) -> Void = { _ in }

    private var activeSelectedHost: DeviceInfo? {
        guard let id = selectedDeviceId else { return nil }
        return hosts.first { $0.id == id }
    }

    var body: some View {
        let current = activeSelectedHost
        let isFiltered = current != nil
        let allLabel = L("全部设备", "All Devices")

        Menu {
            Button {
                select(nil)
            } label: {
                if !isFiltered {
                    Label(allLabel, systemImage: "checkmark")
                } else {
                    Text(allLabel)
                }
            }
            Divider()
            ForEach(hosts) { host in
                let isSelected = current?.id == host.id
                let count = badgeCount(host.id)
                let status = host.online ? "" : L(" · 离线", " · Offline")
                let badge = count > 0 ? " · \(badgeLabel(count))" : ""
                let title = (host.name.isEmpty ? host.id : host.name) + status + badge
                Button {
                    select(host.id)
                } label: {
                    if isSelected {
                        Label(title, systemImage: "checkmark")
                    } else {
                        Text(title)
                    }
                }
            }
        } label: {
            LiquidGlassDeviceFilterLabel(
                isFiltered: isFiltered,
                size: size,
                legacySize: legacySize,
                useGlassChrome: useGlassChrome
            )
        }
        .accessibilityLabel(L("按设备筛选", "Filter by Device"))
        .accessibilityValue(current?.name ?? allLabel)
    }

    private func select(_ nextId: String?) {
        Haptics.light()
        withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
            selectedDeviceId = nextId
        }
        onSelect(nextId)
    }
}

/// Native SwiftUI `.buttonStyle(.glass)` capsule button for secondary / contextual actions.
struct LiquidGlassCapsuleButton: View {
    @Environment(\.leverUseSolidCardButtons) private var useSolidCardButtons
    let title: String
    var systemImage: String? = nil
    var size: LiquidGlassButtonSize = .sm
    var role: ButtonRole? = nil
    var foreground: Color? = nil
    var isLoading: Bool = false
    var fullWidth: Bool = false
    let action: () -> Void

    private var resolvedForeground: Color {
        if let foreground { return foreground }
        if role == .destructive { return LeverTheme.unreadRed }
        return LeverTheme.inkPrimary
    }

    var body: some View {
        if #available(iOS 26.0, *), !useSolidCardButtons {
            Button(role: role) {
                Haptics.light()
                action()
            } label: {
                labelContent
                    .padding(.horizontal, size.horizontalPadding - 4)
                    .padding(.vertical, max(1, size.verticalPadding - 4))
                    .frame(maxWidth: fullWidth ? .infinity : nil)
            }
            .buttonStyle(.glass)
            .buttonBorderShape(.capsule)
            .tint(role == .destructive ? LeverTheme.unreadRed : nil)
        } else {
            Button(role: role) {
                Haptics.light()
                action()
            } label: {
                labelContent
                    .padding(.horizontal, size.horizontalPadding)
                    .frame(height: size.fallbackHeight)
                    .frame(maxWidth: fullWidth ? .infinity : nil)
                    .fixedSize(horizontal: !fullWidth, vertical: false)
                    .background(
                        role == .destructive ? LeverTheme.unreadRed.opacity(0.10) : LeverTheme.surfaceInset,
                        in: Capsule()
                    )
                    .overlay(
                        Capsule().strokeBorder(
                            role == .destructive ? LeverTheme.unreadRed.opacity(0.24) : LeverTheme.hairlineStrong,
                            lineWidth: 0.55
                        )
                    )
                    .contentShape(Capsule())
            }
            .buttonStyle(RigidCardActionButtonStyle(pressedOpacity: 0.72))
        }
    }

    private var labelContent: some View {
        HStack(spacing: 5) {
            if isLoading {
                ProgressView()
                    .controlSize(.mini)
                    .tint(resolvedForeground)
            } else if let systemImage {
                Image(systemName: systemImage)
                    .font(.system(size: size.iconSize, weight: .semibold))
            }
            Text(title)
                .font(.system(size: size.fontSize, weight: .medium))
                .lineLimit(1)
        }
        .foregroundStyle(resolvedForeground)
    }
}

/// Native SwiftUI `.buttonStyle(.glassProminent)` capsule button for primary task-advancing actions.
struct LiquidGlassProminentButton: View {
    @Environment(\.leverUseSolidCardButtons) private var useSolidCardButtons
    let title: String
    var systemImage: String? = nil
    var size: LiquidGlassButtonSize = .sm
    var tint: Color = LeverTheme.inkPrimary
    var foreground: Color = LeverTheme.canvas
    var isLoading: Bool = false
    var fullWidth: Bool = false
    let action: () -> Void

    var body: some View {
        if #available(iOS 26.0, *), !useSolidCardButtons {
            Button {
                Haptics.medium()
                action()
            } label: {
                labelContent
                    .padding(.horizontal, size.horizontalPadding - 3)
                    .padding(.vertical, max(1.5, size.verticalPadding - 3.5))
                    .frame(maxWidth: fullWidth ? .infinity : nil)
            }
            .buttonStyle(.glassProminent)
            .buttonBorderShape(.capsule)
            .tint(tint)
        } else {
            Button {
                Haptics.medium()
                action()
            } label: {
                labelContent
                    .padding(.horizontal, size.horizontalPadding + 2)
                    .frame(height: size.fallbackHeight)
                    .frame(maxWidth: fullWidth ? .infinity : nil)
                    .fixedSize(horizontal: !fullWidth, vertical: false)
                    .background(tint, in: Capsule())
                    .contentShape(Capsule())
            }
            .buttonStyle(RigidCardActionButtonStyle(pressedOpacity: 0.78))
        }
    }

    private var labelContent: some View {
        HStack(spacing: 5.5) {
            if isLoading {
                ProgressView()
                    .controlSize(.mini)
                    .tint(foreground)
            } else if let systemImage {
                Image(systemName: systemImage)
                    .font(.system(size: size.iconSize, weight: .semibold))
            }
            Text(title)
                .font(.system(size: size.fontSize, weight: .semibold))
                .lineLimit(1)
        }
        .foregroundStyle(foreground)
    }
}

// MARK: - Liquid Glass Segmented Switcher

struct SegmentedOptionItem<T: Hashable>: Identifiable {
    let value: T
    let title: String
    var systemImage: String? = nil
    var badge: Int = 0
    var badgeTone: StatusPillTone = .neutral

    var id: T { value }
}

struct LiquidGlassSegmentedBar<T: Hashable>: View {
    let items: [SegmentedOptionItem<T>]
    @Binding var selection: T
    @Namespace private var thumbNamespace

    var body: some View {
        if #available(iOS 26.0, *) {
            Picker("", selection: $selection) {
                ForEach(items) { item in
                    segmentLabel(for: item)
                        .tag(item.value)
                }
            }
            .pickerStyle(.segmented)
            .labelsHidden()
            .controlSize(.regular)
            .glassEffect(.regular, in: Capsule())
        } else {
            legacySegmentedBar
        }
    }

    @ViewBuilder
    private func segmentLabel(for item: SegmentedOptionItem<T>) -> some View {
        let title = formattedTitle(for: item)
        if let icon = item.systemImage {
            Label(title, systemImage: icon)
        } else {
            Text(title)
        }
    }

    private func formattedTitle(for item: SegmentedOptionItem<T>) -> String {
        guard item.badge > 0 else { return item.title }
        let badgeText = item.badge > 99 ? "99+" : "\(item.badge)"
        return "\(item.title) \(badgeText)"
    }

    private var legacySegmentedBar: some View {
        HStack(spacing: 3) {
            ForEach(items) { item in
                let active = selection == item.value
                Button {
                    guard selection != item.value else { return }
                    Haptics.light()
                    withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                        selection = item.value
                    }
                } label: {
                    HStack(spacing: 5) {
                        if let icon = item.systemImage {
                            Image(systemName: icon)
                                .font(.system(size: 12, weight: active ? .semibold : .medium))
                        }
                        Text(item.title)
                            .font(.system(size: 13.5, weight: active ? .semibold : .medium))
                            .lineLimit(1)

                        if item.badge > 0 {
                            Text(item.badge > 99 ? "99+" : "\(item.badge)")
                                .font(.system(size: 11, weight: .semibold).monospacedDigit())
                                .foregroundStyle(badgeForeground(active: active, tone: item.badgeTone))
                                .padding(.horizontal, item.badge > 9 ? 5.5 : 0)
                                .frame(minWidth: 18, minHeight: 18)
                                .background(badgeBackground(active: active, tone: item.badgeTone), in: Capsule())
                        }
                    }
                    .foregroundStyle(active ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                    .frame(maxWidth: .infinity)
                    .frame(height: 30)
                    .background {
                        if active {
                            Capsule()
                                .fill(LeverTheme.segmentedThumb)
                                .overlay(
                                    Capsule()
                                        .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                                )
                                .shadow(color: Color.black.opacity(0.06), radius: 3, x: 0, y: 1)
                                .matchedGeometryEffect(id: "liquidSegmentedThumb", in: thumbNamespace)
                        }
                    }
                    .contentShape(Capsule())
                }
                .buttonStyle(.plain)
            }
        }
        .padding(3)
        .background(LeverTheme.surfaceInset, in: Capsule())
        .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
    }

    private func badgeForeground(active: Bool, tone: StatusPillTone) -> Color {
        switch tone {
        case .attention: LeverTheme.approvalAmber
        case .danger: LeverTheme.unreadRed
        case .running, .positive: LeverTheme.runningEmerald
        case .neutral: active ? LeverTheme.surface : LeverTheme.inkSecondary
        }
    }

    private func badgeBackground(active: Bool, tone: StatusPillTone) -> Color {
        switch tone {
        case .attention: LeverTheme.approvalAmberSoft
        case .danger: LeverTheme.unreadRed.opacity(0.14)
        case .running, .positive: LeverTheme.runningEmeraldSoft
        case .neutral: active ? LeverTheme.inkPrimary : LeverTheme.surfacePill
        }
    }
}

// MARK: - Zero-Invalidation Workbench Tab Pager & Scroll-Away Tab Strip

/// Isolates active sub-tab selection and vertical scroll-collapse telemetry so parent workbench
/// views (`WorksView`, `AutomationsView`) and sibling pages never re-evaluate during 120Hz
/// tab switches or list scrolling.
@Observable
@MainActor
final class WorkbenchTabChromeState<Tab: Hashable> {
    var selection: Tab
    var activeScrollY: CGFloat = 0
    var isTabBarCollapsed: Bool = false

    @ObservationIgnored let initialSelection: Tab
    @ObservationIgnored var tabStripHeight: CGFloat = 40
    @ObservationIgnored var isProgrammaticScroll: Bool = false
    @ObservationIgnored private var scrollYByTab: [Tab: CGFloat] = [:]

    private let collapseThreshold: CGFloat = 20
    private let expandThreshold: CGFloat = 8

    init(initial: Tab) {
        self.initialSelection = initial
        self.selection = initial
    }

    func updateScrollY(_ rawScrollY: CGFloat, for tab: Tab) {
        let clamped = min(tabStripHeight + 12, max(-120, rawScrollY))
        scrollYByTab[tab] = clamped
        guard tab == selection else { return }
        applyActiveScrollY(clamped, animatedCollapse: true)
    }

    func select(_ next: Tab, animated: Bool = true) {
        guard selection != next else { return }
        selection = next
        let nextScrollY = scrollYByTab[next] ?? 0
        if animated {
            withAnimation(.snappy(duration: 0.22, extraBounce: 0)) {
                applyActiveScrollY(nextScrollY, animatedCollapse: false)
            }
        } else {
            applyActiveScrollY(nextScrollY, animatedCollapse: false)
        }
    }

    private func applyActiveScrollY(_ clamped: CGFloat, animatedCollapse: Bool) {
        if abs(activeScrollY - clamped) > 0.25 {
            activeScrollY = clamped
        }
        let nextCollapsed: Bool
        if !isTabBarCollapsed && clamped >= collapseThreshold {
            nextCollapsed = true
        } else if isTabBarCollapsed && clamped <= expandThreshold {
            nextCollapsed = false
        } else {
            nextCollapsed = isTabBarCollapsed
        }
        if nextCollapsed != isTabBarCollapsed {
            if animatedCollapse {
                withAnimation(.spring(response: 0.26, dampingFraction: 0.88)) {
                    isTabBarCollapsed = nextCollapsed
                }
            } else {
                isTabBarCollapsed = nextCollapsed
            }
        }
    }
}

/// Floats the secondary Liquid Glass tab strip below the fixed top title row and scrolls it
/// smoothly away 1:1 with downward content scroll (and downward with pull-to-refresh) without
/// mutating `safeAreaBar` height or causing list jumps.
struct WorkbenchFloatingTabStrip<Tab: Hashable, Content: View>: View {
    var chromeState: WorkbenchTabChromeState<Tab>
    let onMeasureHeight: (CGFloat) -> Void
    let content: Content

    init(
        chromeState: WorkbenchTabChromeState<Tab>,
        onMeasureHeight: @escaping (CGFloat) -> Void,
        @ViewBuilder content: () -> Content
    ) {
        self.chromeState = chromeState
        self.onMeasureHeight = onMeasureHeight
        self.content = content()
    }

    var body: some View {
        let scrollY = chromeState.activeScrollY
        let slotHeight = max(chromeState.tabStripHeight, 36)
        let positiveScroll = max(0, scrollY)
        let fadeStart = slotHeight * 0.20
        let fadeRange = max(slotHeight * 0.70, 18)
        let fadeProgress = min(1, max(0, (positiveScroll - fadeStart) / fadeRange))
        let verticalOffset: CGFloat = scrollY < 0
            ? min(120, -scrollY)
            : -min(slotHeight, positiveScroll)

        content
            .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { measured in
                if measured > 10, abs(chromeState.tabStripHeight - measured) > 0.5 {
                    chromeState.tabStripHeight = measured
                    onMeasureHeight(measured)
                }
            }
            .opacity(Double(1 - fadeProgress))
            .offset(y: verticalOffset)
            .allowsHitTesting(positiveScroll < slotHeight * 0.55)
            .frame(maxWidth: .infinity, alignment: .top)
            .mask(alignment: .top) {
                // Clip cleanly at the top seam under the floating title bar while preserving
                // horizontal glass glow/shadows and unrestricted downward pull-to-refresh travel.
                Rectangle()
                    .padding(.horizontal, -24)
                    .padding(.bottom, -200)
            }
    }
}

/// Compact Liquid Glass dropdown pill shown next to the page title once the secondary tab strip
/// scrolls out of view, letting users see or switch tabs without scrolling back up.
struct WorkbenchCollapsedTabMenu<Tab: Hashable>: View {
    let items: [SegmentedOptionItem<Tab>]
    var chromeState: WorkbenchTabChromeState<Tab>

    var body: some View {
        if chromeState.isTabBarCollapsed,
           let active = items.first(where: { $0.value == chromeState.selection }) {
            let dotColor: Color? = {
                guard active.badge > 0 else { return nil }
                switch active.badgeTone {
                case .attention: return LeverTheme.approvalAmber
                case .danger: return LeverTheme.unreadRed
                case .running, .positive: return LeverTheme.runningEmerald
                case .neutral: return nil
                }
            }()

            let pillContent = HStack(spacing: 4.5) {
                if let dotColor {
                    Circle()
                        .fill(dotColor)
                        .frame(width: 5.5, height: 5.5)
                }
                Text(active.title)
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)
                Image(systemName: "chevron.down")
                    .font(.system(size: 9, weight: .bold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.horizontal, 9.5)
            .frame(height: 27)
            .contentShape(Capsule())

            Menu {
                ForEach(items) { item in
                    Button {
                        Haptics.light()
                        chromeState.select(item.value, animated: true)
                    } label: {
                        let label = item.badge > 0
                            ? "\(item.title) (\(item.badge > 99 ? "99+" : "\(item.badge)"))"
                            : item.title
                        if item.value == chromeState.selection {
                            Label(label, systemImage: "checkmark")
                        } else {
                            Text(label)
                        }
                    }
                }
            } label: {
                if #available(iOS 26.0, *) {
                    pillContent.glassEffect(.regular.interactive(), in: Capsule())
                } else {
                    pillContent
                        .background(LeverTheme.surfaceInset, in: Capsule())
                        .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                }
            }
            .transition(.opacity)
            .accessibilityLabel(L("切换标签，当前：\(active.title)", "Switch tab, current: \(active.title)"))
        }
    }
}

/// Horizontally swipeable paging container synchronized bidirectionally with `WorkbenchTabChromeState`.
/// Keeps sibling pages isolated so tab taps and horizontal swipes run at 120Hz with zero page rebuilds.
struct HorizontalTabPager<Selection: Hashable, Content: View>: View {
    var chromeState: WorkbenchTabChromeState<Selection>
    let content: Content

    @State private var scrollPosition: Selection?

    init(chromeState: WorkbenchTabChromeState<Selection>, @ViewBuilder content: () -> Content) {
        self.chromeState = chromeState
        self.content = content()
        self._scrollPosition = State(initialValue: chromeState.initialSelection)
    }

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 0) {
                content
            }
            .scrollTargetLayout()
        }
        .scrollTargetBehavior(.paging)
        .scrollPosition(id: $scrollPosition)
        .onScrollPhaseChange { _, newPhase in
            switch newPhase {
            case .interacting:
                chromeState.isProgrammaticScroll = false
            case .idle:
                let wasProgrammatic = chromeState.isProgrammaticScroll
                chromeState.isProgrammaticScroll = false
                if !wasProgrammatic, let settled = scrollPosition, settled != chromeState.selection {
                    chromeState.select(settled, animated: true)
                }
            default:
                break
            }
        }
        .onChange(of: scrollPosition) { _, newValue in
            guard let newValue else { return }
            if chromeState.isProgrammaticScroll {
                if newValue == chromeState.selection {
                    chromeState.isProgrammaticScroll = false
                }
                return
            }
            guard newValue != chromeState.selection else { return }
            Haptics.light()
            chromeState.select(newValue, animated: true)
        }
        .background {
            PagerSelectionSyncBridge(
                chromeState: chromeState,
                scrollPosition: $scrollPosition
            )
        }
    }
}

private struct PagerSelectionSyncBridge<Selection: Hashable>: View {
    var chromeState: WorkbenchTabChromeState<Selection>
    @Binding var scrollPosition: Selection?

    var body: some View {
        Color.clear
            .allowsHitTesting(false)
            .onChange(of: chromeState.selection) { _, newValue in
                guard scrollPosition != newValue else { return }
                chromeState.isProgrammaticScroll = true
                withAnimation(.snappy(duration: 0.22, extraBounce: 0)) {
                    scrollPosition = newValue
                }
            }
    }
}

// MARK: - Liquid Glass Search Field

struct LiquidGlassSearchField: View {
    let placeholder: String
    @Binding var text: String
    var onClose: (() -> Void)? = nil
    @FocusState private var isFocused: Bool

    var body: some View {
        LiquidGlassGroup(spacing: 8) {
            HStack(spacing: 8) {
                fieldCapsule

                if let onClose {
                    LiquidGlassIconButton(
                        systemImage: "xmark",
                        accessibilityLabel: L("关闭搜索", "Close search"),
                        size: 38,
                        iconSize: 13.5,
                        action: {
                            text = ""
                            isFocused = false
                            onClose()
                        }
                    )
                }
            }
        }
        .onAppear {
            if onClose != nil {
                isFocused = true
            }
        }
    }

    @ViewBuilder
    private var fieldCapsule: some View {
        let inner = HStack(spacing: 8) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 14.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)

            TextField(placeholder, text: $text)
                .focused($isFocused)
                .font(.system(size: 14.5))
                .foregroundStyle(LeverTheme.inkPrimary)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .submitLabel(.search)

            if !text.isEmpty {
                Button {
                    Haptics.light()
                    text = ""
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 15))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("清空搜索词", "Clear search"))
            }
        }
        .padding(.horizontal, 13)
        .frame(height: 38)
        .contentShape(Capsule())

        if #available(iOS 26.0, *) {
            inner.glassEffect(.regular.interactive(), in: Capsule())
        } else {
            inner
                .background(LeverTheme.surfaceInset, in: Capsule())
                .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
        }
    }
}

// MARK: - Unified Liquid Glass Detail Navigation Header

struct LiquidGlassNavHeader<Trailing: View>: View {
    let title: String
    var subtitle: String? = nil
    var showsTitle: Bool = true
    var backSystemImage: String = "chevron.left"
    let onBack: () -> Void
    @ViewBuilder var trailing: () -> Trailing

    var body: some View {
        LiquidGlassGroup(spacing: 8) {
            HStack(spacing: 8) {
                LiquidGlassIconButton(
                    systemImage: backSystemImage,
                    accessibilityLabel: backSystemImage == "xmark" ? L("关闭", "Close") : L("返回", "Back"),
                    size: 38,
                    iconSize: backSystemImage == "xmark" ? 14.5 : 16,
                    action: onBack
                )

                if showsTitle || (subtitle?.isEmpty == false) {
                    titlePill
                        .transition(.opacity.combined(with: .scale(scale: 0.96, anchor: .leading)))
                }

                Spacer(minLength: 0)

                trailing()
            }
        }
        .padding(.horizontal, 12)
        .padding(.top, 4)
        .padding(.bottom, 8)
    }

    @ViewBuilder
    private var titlePill: some View {
        let content = HStack(spacing: 6) {
            if showsTitle {
                Text(title)
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)
                    .truncationMode(.tail)
            }

            if let subtitle, !subtitle.isEmpty {
                if showsTitle {
                    Text("·")
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                Text(subtitle)
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
            }
        }

        if #available(iOS 26.0, *) {
            content
                .padding(.horizontal, 13)
                .frame(height: 38)
                .glassEffect(.regular, in: Capsule())
        } else {
            content
                .padding(.horizontal, 10)
                .frame(height: 36)
                .background(LeverTheme.surfaceInset, in: Capsule())
        }
    }
}

// MARK: - Workbench Cards, Semantic Pills & Avatar Stacks

enum StatusPillTone: Hashable {
    case running
    case positive
    case attention
    case danger
    case neutral
}

struct WorkbenchStatusPill: View {
    let text: String
    var systemImage: String? = nil
    var showDot: Bool = false
    var tone: StatusPillTone = .neutral

    private var fg: Color {
        switch tone {
        case .running, .positive: LeverTheme.runningEmerald
        case .attention: LeverTheme.approvalAmber
        case .danger: LeverTheme.unreadRed
        case .neutral: LeverTheme.inkSecondary
        }
    }

    private var bg: Color {
        switch tone {
        case .running, .positive: LeverTheme.runningEmeraldSoft
        case .attention: LeverTheme.approvalAmberSoft
        case .danger: LeverTheme.unreadRed.opacity(0.12)
        case .neutral: LeverTheme.surfaceInset
        }
    }

    var body: some View {
        HStack(spacing: 4.5) {
            if let systemImage {
                Image(systemName: systemImage)
                    .font(.system(size: 10.5, weight: .semibold))
            } else if showDot {
                Circle()
                    .fill(fg)
                    .frame(width: 6, height: 6)
            }
            Text(text)
                .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                .lineLimit(1)
        }
        .foregroundStyle(fg)
        .padding(.horizontal, 8)
        .padding(.vertical, 3.5)
        .background(bg, in: Capsule())
    }
}

struct WorkbenchCard<Content: View>: View {
    var padding: CGFloat = 14
    var cornerRadius: CGFloat = 14
    @ViewBuilder let content: () -> Content

    var body: some View {
        content()
            .padding(padding)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                    .fill(LeverTheme.surface)
                    .overlay(
                        RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )
            )
    }
}

struct WorkbenchSectionHeader: View {
    let title: String
    var count: Int? = nil
    var subtitle: String? = nil

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 6) {
            Text(title)
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(LeverTheme.inkSecondary)

            if let count {
                Text("\(count)")
                    .font(.system(size: 12, weight: .medium).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkTertiary)
            }

            if let subtitle, !subtitle.isEmpty {
                Spacer(minLength: 4)
                Text(subtitle)
                    .font(.system(size: 11.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(1)
            } else {
                Spacer(minLength: 0)
            }
        }
        .padding(.horizontal, 4)
    }
}

/// Overlapping 1..4 Agent avatars matching Desktop `automation-avatar-stack`.
struct AgentAvatarStack: View {
    let store: LeverStore
    let deviceId: String
    let agentIds: [String]
    var size: CGFloat = 24

    private var uniqueIds: [String] {
        var seen = Set<String>()
        return agentIds.filter { !$0.isEmpty && seen.insert($0).inserted }
    }

    var body: some View {
        let shown = Array(uniqueIds.prefix(4))
        if shown.isEmpty {
            Circle()
                .fill(LeverTheme.surfaceInset)
                .frame(width: size, height: size)
                .overlay(
                    Image(systemName: "person.slash")
                        .font(.system(size: size * 0.44, weight: .medium))
                        .foregroundStyle(LeverTheme.inkTertiary)
                )
        } else {
            HStack(spacing: -size * 0.28) {
                ForEach(Array(shown.enumerated()), id: \.offset) { idx, aid in
                    let rec = store.agentRecord(deviceId: deviceId, agentId: aid)
                    AgentAvatarView(
                        name: rec?.title ?? "AG",
                        avatar: rec?.avatar,
                        avatarSpec: rec?.avatarSpec,
                        deviceId: deviceId,
                        store: store,
                        seed: aid,
                        size: size
                    )
                    .overlay(Circle().strokeBorder(LeverTheme.surface, lineWidth: 1.5))
                    .zIndex(Double(shown.count - idx))
                }
            }
        }
    }
}

/// Pulse bar visualizing `Automation.recentRuns`, aligned with Desktop `AutomationSparkline`.
struct AutomationPulseDots: View {
    let runs: [AutomationRunSummary]
    var maxSlots: Int = 7
    var dotWidth: CGFloat = 4.5
    var dotHeight: CGFloat = 13
    var emptyHeight: CGFloat = 8
    var spacing: CGFloat = 3.5

    private var slots: [AutomationRunSummary?] {
        let count = max(1, maxSlots)
        let recent = Array(runs.prefix(count).reversed())
        let padCount = max(0, count - recent.count)
        return Array(repeating: nil, count: padCount) + recent.map { Optional($0) }
    }

    var body: some View {
        HStack(spacing: spacing) {
            ForEach(Array(slots.enumerated()), id: \.offset) { _, item in
                RoundedRectangle(cornerRadius: max(1.5, dotWidth / 2.2), style: .continuous)
                    .fill(color(for: item?.status))
                    .frame(width: dotWidth, height: item == nil ? emptyHeight : dotHeight)
            }
        }
        .accessibilityHidden(true)
    }

    private func color(for status: String?) -> Color {
        guard let status else { return LeverTheme.inkTertiary.opacity(0.22) }
        switch status {
        case "completed":
            return LeverTheme.runningEmerald
        case "running", "starting", "queued":
            return LeverTheme.syncBlue
        case "waiting_user":
            return LeverTheme.approvalAmber
        case "failed":
            return LeverTheme.unreadRed
        default:
            return LeverTheme.inkTertiary.opacity(0.45)
        }
    }
}
