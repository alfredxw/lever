import {
  memo,
  useEffect,
  useId,
  useRef,
  useState,
  type KeyboardEvent,
  type PointerEvent,
  type ReactNode,
} from "react";
import { useTranslation } from "react-i18next";
import { isDesktopApp, desktopRuntime } from "@/api/desktop";
import {
  animate,
  motion,
  useMotionValue,
  useReducedMotion,
  type MotionStyle,
} from "motion/react";
import {
  DndContext,
  closestCenter,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import {
  SortableContext,
  arrayMove,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { PointerSensor } from "@/lib/dndSensors";
import { cn } from "@/lib/utils";
import type { HostId } from "@/api/hostContext";
import type { ProviderInfo } from "@/api/types.gen";
import {
  ActionContextMenu,
  rowMenuHandlers,
  type MenuAction,
  type MenuAnchor,
} from "@/components/ui/action-context-menu";
import { PluginViewIcon } from "@/features/plugins/views/PluginViewIcon";
import {
  formatPluginViewBadgeCount,
  pluginPrimaryPage,
  type PluginPrimaryPage,
  type PluginViewBadge,
  type PluginViewDescriptor,
} from "@/features/plugins/views/pluginViewsModel";
import { SubscriptionUsage } from "@/features/runtime/SubscriptionUsage";
import { CloudAccountFooter } from "@/features/cloud/CloudAccountFooter";
import { DeviceEndorsementRailPill } from "@/features/cloud/DeviceEndorsementPrompt";
import type { CloudDeviceView } from "@/features/cloud/cloudStatusModel";
import { usePreferences } from "@/features/settings/Preferences";
import {
  ariaShortcut,
  binding,
  formatShortcut,
} from "@/features/settings/shortcuts";

const STORAGE_KEY = "lever:navigation";
const NAVIGATION_ITEM_SIZE = 36;
const NAVIGATION_INSET = 8;
export const ICON_RAIL_WIDTH = NAVIGATION_ITEM_SIZE + 2 * NAVIGATION_INSET;
const MIN_EXPANDED_WIDTH = 112;
const DEFAULT_EXPANDED_WIDTH = 128;
export const NAVIGATION_MAX_WIDTH = 288;
const MAX = NAVIGATION_MAX_WIDTH;
const macDesktop =
  isDesktopApp() && desktopRuntime().platform === "darwin" ? desktopRuntime() : undefined;

function readTitleBarInset() {
  if (!macDesktop) return;
  const inset = Number.parseFloat(
    getComputedStyle(document.documentElement).getPropertyValue(
      "--desktop-titlebar-inset-left",
    ),
  );
  return Number.isFinite(inset) ? inset : undefined;
}

type Sizing = { expanded: boolean; width: number };
function readSizing(): Sizing {
  try {
    const value = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? "null");
    if (typeof value?.expanded === "boolean" && Number.isFinite(value.width))
      return {
        expanded: value.expanded,
        width: clampWidth(value.width, ICON_RAIL_WIDTH + 1),
      };
  } catch {
    /* Restore defaults if an old preference is invalid. */
  }
  return { expanded: true, width: DEFAULT_EXPANDED_WIDTH };
}
const clampWidth = (width: number, minimum: number) =>
  Math.max(minimum, Math.min(MAX, Math.round(width)));

/** The gesture previews locally. Only pointer-up or a keyboard action saves it. */
function useNavigationSizing(continuousResize: boolean) {
  const minimumExpanded = continuousResize
    ? ICON_RAIL_WIDTH + 1
    : MIN_EXPANDED_WIDTH;
  const widthOf = (sizing: Sizing) =>
    sizing.expanded ? Math.max(sizing.width, minimumExpanded) : ICON_RAIL_WIDTH;
  const [saved, setSaved] = useState(readSizing);
  const [preview, setPreview] = useState<Sizing | null>(null);
  const width = useMotionValue(widthOf(saved));
  const reduceMotion = useReducedMotion();
  const gesture = useRef<{
    pointer: number;
    startX: number;
    startWidth: number;
    original: Sizing;
    next: Sizing;
    handle: HTMLDivElement;
  } | null>(null);
  const settle = (next: Sizing) => {
    animate(width, widthOf(next), {
      duration: reduceMotion ? 0 : 0.22,
      ease: continuousResize ? [0.4, 0, 0.2, 1] : [0.22, 1, 0.36, 1],
    });
  };
  const commit = (next: Sizing) => {
    setSaved(next);
    settle(next);
    localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
  };
  const finish = (save: boolean) => {
    const current = gesture.current;
    if (!current) return;
    gesture.current = null;
    if (current.handle.hasPointerCapture(current.pointer))
      current.handle.releasePointerCapture(current.pointer);
    setPreview(null);
    if (save) commit(current.next);
    else settle(current.original);
  };
  useEffect(() => {
    const cancel = () => finish(false);
    const escape = (event: globalThis.KeyboardEvent) => {
      if (event.key === "Escape" && gesture.current) {
        event.preventDefault();
        cancel();
      }
    };
    window.addEventListener("blur", cancel);
    window.addEventListener("keydown", escape);
    return () => {
      cancel();
      window.removeEventListener("blur", cancel);
      window.removeEventListener("keydown", escape);
    };
  }, [minimumExpanded, reduceMotion, width]);
  const move = (event: PointerEvent<HTMLDivElement>) => {
    const current = gesture.current;
    if (!current || current.pointer !== event.pointerId) return;
    const requested = current.startWidth + event.clientX - current.startX;
    const expanded = continuousResize
      ? Math.round(requested) > ICON_RAIL_WIDTH
      : requested >= minimumExpanded - (current.next.expanded ? 8 : 0);
    current.next = {
      expanded,
      width: expanded
        ? clampWidth(requested, minimumExpanded)
        : current.original.width,
    };
    // Preview the pointer width directly via the MotionValue (no React render
    // per pointermove pixel); only sync React state when expanded flips.
    width.set(Math.max(ICON_RAIL_WIDTH, Math.min(MAX, requested)));
    setPreview((prev) =>
      prev && prev.expanded === current.next.expanded ? prev : current.next,
    );
  };
  const keyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (gesture.current) return;
    let next = saved;
    switch (event.key) {
      case "Enter":
      case " ":
        next = { ...saved, expanded: !saved.expanded };
        break;
      case "Home":
        next = { ...saved, expanded: false };
        break;
      case "End":
        next = { expanded: true, width: MAX };
        break;
      case "ArrowLeft": {
        if (!saved.expanded) return;
        const current = widthOf(saved);
        const requested = current - 8;
        const expanded = continuousResize
          ? requested > ICON_RAIL_WIDTH
          : current > minimumExpanded;
        next = {
          expanded,
          width: expanded
            ? clampWidth(requested, minimumExpanded)
            : saved.width,
        };
        break;
      }
      case "ArrowRight":
        next = {
          expanded: true,
          width: saved.expanded
            ? clampWidth(widthOf(saved) + 8, minimumExpanded)
            : saved.width,
        };
        break;
      default:
        return;
    }
    event.preventDefault();
    commit(next);
  };
  return {
    sizing: preview ?? saved,
    restingWidth: widthOf(preview ?? saved),
    width,
    resizing: preview !== null,
    toggle: () => {
      if (!gesture.current) commit({ ...saved, expanded: !saved.expanded });
    },
    handleProps: {
      onPointerDown: (event: PointerEvent<HTMLDivElement>) => {
        if (event.button !== 0 || !event.isPrimary || gesture.current) return;
        event.preventDefault();
        width.stop();
        gesture.current = {
          pointer: event.pointerId,
          startX: event.clientX,
          startWidth: event.currentTarget
            .closest("nav")!
            .getBoundingClientRect().width,
          original: saved,
          next: saved,
          handle: event.currentTarget,
        };
        event.currentTarget.setPointerCapture(event.pointerId);
        setPreview(saved);
      },
      onPointerMove: move,
      onPointerUp: (event: PointerEvent<HTMLDivElement>) => {
        if (gesture.current?.pointer !== event.pointerId) return;
        move(event);
        finish(true);
      },
      onPointerCancel: () => finish(false),
      onLostPointerCapture: () => finish(false),
      onKeyDown: keyDown,
    },
  };
}

export type NavigationSizing = ReturnType<typeof useNavigationSizing>;

export type BuiltinPrimaryPage =
  | "agents"
  | "tasks"
  | "automations"
  | "skills"
  | "plugins"
  | "settings";

export type PrimaryPage = BuiltinPrimaryPage | PluginPrimaryPage;

type NavigationProps = {
  page: PrimaryPage;
  providers: ProviderInfo[];
  activeHostId?: HostId;
  pluginViews?: readonly PluginViewDescriptor[];
  pluginViewBadges?: ReadonlyMap<string, PluginViewBadge>;
  agentsAlert?: boolean;
  taskAlert?: boolean;
  settingsAlert?: boolean;
  pendingEndorseDevices?: readonly CloudDeviceView[];
  showEndorseRailPill?: boolean;
  onReviewPendingEndorse?: () => void;
  onPreview: (page: BuiltinPrimaryPage) => void;
  onAgents: () => void;
  onTasks: () => void;
  onAutomations: () => void;
  onSkills: () => void;
  onUsageStats: () => void;
  onSettings: () => void;
  onOpenCloudSettings?: () => void;
  onOpenAccountSettings?: () => void;
  onPlugins: () => void;
  onSelectPluginView?: (item: PluginViewDescriptor) => void;
  onReloadPluginView?: (item: PluginViewDescriptor) => void;
  onUnpinPluginView?: (item: PluginViewDescriptor) => void;
  onOpenPluginSettings?: (pluginId: string) => void;
  onReorderPluginViews?: (orderedKeys: string[]) => void;
};

export function WorkbenchShell({
  children,
  topBanner,
  secondarySidebarWidth,
  customNavigation,
  className,
  ...navigationProps
}: NavigationProps & {
  children: ReactNode;
  topBanner?: ReactNode;
  secondarySidebarWidth: number | null;
  customNavigation?: (navigation: NavigationSizing) => ReactNode;
  className?: string;
}) {
  const [titleBarInset, setTitleBarInset] = useState(readTitleBarInset);
  useEffect(() => {
    if (!macDesktop) return;
    const update = () => setTitleBarInset(readTitleBarInset());
    document.documentElement.addEventListener("lever-frame", update);
    update();
    return () => document.documentElement.removeEventListener("lever-frame", update);
  }, []);
  // Desktop shell reports zero inset when macOS hides the buttons in full screen.
  const fullScreen = titleBarInset === 0;
  const navigation = useNavigationSizing(!!macDesktop);
  return (
    <motion.div
      className={cn("app-shell", className)}
      data-desktop-fullscreen={fullScreen || undefined}
      style={
        {
          "--navigation-motion-width": navigation.width,
          "--navigation-collapsed-width": ICON_RAIL_WIDTH,
          "--navigation-item-size": `${NAVIGATION_ITEM_SIZE}px`,
          "--navigation-inset": `${NAVIGATION_INSET}px`,
          "--desktop-titlebar-inset": titleBarInset,
          "--secondary-sidebar-width": secondarySidebarWidth
            ? `${secondarySidebarWidth}px`
            : undefined,
        } as MotionStyle
      }
    >
      {customNavigation ? (
        customNavigation(navigation)
      ) : (
        <PrimaryNavigation {...navigationProps} navigation={navigation} />
      )}
      {topBanner ? (
        <div className="workbench-shell-stage">
          {topBanner}
          {children}
        </div>
      ) : (
        children
      )}
    </motion.div>
  );
}

export function NavIcon({
  name,
  size = 19,
}: {
  name: BuiltinPrimaryPage;
  size?: number;
}) {
  const maskId = useId();
  switch (name) {
    case "agents":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          aria-hidden="true"
        >
          <defs>
            <mask id={maskId}>
              <rect width="24" height="24" fill="white" />
              <path
                d="M2.696 12.708a1 1 0 0 0-.058-.785 7 7 0 1 1 3.518 3.473 1 1 0 0 0-.744-.061l-2.155.63a1 1 0 0 1-1.236-1.167z"
                fill="black"
                stroke="black"
                strokeWidth="3.2"
                strokeLinejoin="round"
              />
            </mask>
          </defs>
          <path
            d="M21.304 18.708a1 1 0 0 1 .058-.785 7 7 0 1 0-3.518 3.473 1 1 0 0 1 .744-.061l2.155.63a1 1 0 0 0 1.236-1.167z"
            fill="currentColor"
            mask={`url(#${maskId})`}
          />
          <path
            d="M2.696 12.708a1 1 0 0 0-.058-.785 7 7 0 1 1 3.518 3.473 1 1 0 0 0-.744-.061l-2.155.63a1 1 0 0 1-1.236-1.167z"
            fill="currentColor"
          />
        </svg>
      );
    case "tasks":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="currentColor"
          fillRule="evenodd"
          aria-hidden="true"
        >
          <path d="M6 2.5h12A3.5 3.5 0 0 1 21.5 6v12a3.5 3.5 0 0 1-3.5 3.5H6A3.5 3.5 0 0 1 2.5 18V6A3.5 3.5 0 0 1 6 2.5Zm1.5 4a1 1 0 0 0-1 1v6a1 1 0 1 0 2 0v-6a1 1 0 0 0-1-1Zm4.5 0a1 1 0 0 0-1 1v3a1 1 0 1 0 2 0v-3a1 1 0 0 0-1-1Zm4.5 0a1 1 0 0 0-1 1v8.5a1 1 0 1 0 2 0V7.5a1 1 0 0 0-1-1Z" />
        </svg>
      );
    case "automations":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          aria-hidden="true"
        >
          <defs>
            <mask id={maskId}>
              <rect width="24" height="24" fill="white" />
              <path
                d="M7.8 14.8c3.5 0 4.9-5.6 8.4-5.6a2.8 2.8 0 0 1 0 5.6c-3.5 0-4.9-5.6-8.4-5.6a2.8 2.8 0 1 0 0 5.6"
                fill="none"
                stroke="black"
                strokeWidth="2"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </mask>
          </defs>
          <circle
            cx="12"
            cy="12"
            r="9.5"
            fill="currentColor"
            mask={`url(#${maskId})`}
          />
        </svg>
      );
    case "skills":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="currentColor"
          aria-hidden="true"
        >
          <path d="M10.22 2.95a.85.85 0 0 1 1.56 0l1.28 4.82a2.5 2.5 0 0 0 1.77 1.77l4.82 1.28a.85.85 0 0 1 0 1.56l-4.82 1.28a2.5 2.5 0 0 0-1.77 1.77l-1.28 4.82a.85.85 0 0 1-1.56 0l-1.28-4.82a2.5 2.5 0 0 0-1.77-1.77l-4.82-1.28a.85.85 0 0 1 0-1.56l4.82-1.28a2.5 2.5 0 0 0 1.77-1.77z" />
          <path d="M19.15 2.2a.4.4 0 0 1 .7 0l.48 1.52a.9.9 0 0 0 .55.55l1.52.48a.4.4 0 0 1 0 .7l-1.52.48a.9.9 0 0 0-.55.55l-.48 1.52a.4.4 0 0 1-.7 0l-.48-1.52a.9.9 0 0 0-.55-.55l-1.52-.48a.4.4 0 0 1 0-.7l1.52-.48a.9.9 0 0 0 .55-.55z" />
          <circle cx="4.5" cy="19.5" r="1.8" />
        </svg>
      );
    case "plugins":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="currentColor"
          aria-hidden="true"
        >
          <rect x="2.5" y="6.5" width="7" height="7" rx="1.75" />
          <rect x="2.5" y="15" width="7" height="7" rx="1.75" />
          <rect x="11" y="15" width="7" height="7" rx="1.75" />
          <rect x="14" y="2" width="7.5" height="7.5" rx="1.75" />
        </svg>
      );
    case "settings":
      return (
        <svg
          width={size}
          height={size}
          viewBox="0 0 24 24"
          fill="currentColor"
          fillRule="evenodd"
          aria-hidden="true"
        >
          <path d="M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915ZM12 8.6a3.4 3.4 0 1 0 0 6.8 3.4 3.4 0 0 0 0-6.8Z" />
        </svg>
      );
  }
}

function SortablePluginNavItem({
  item,
  active,
  badge,
  onSelect,
  onReload,
  onUnpin,
  onOpenSettings,
}: {
  item: PluginViewDescriptor;
  active: boolean;
  badge?: PluginViewBadge;
  onSelect: () => void;
  onReload?: () => void;
  onUnpin?: () => void;
  onOpenSettings?: () => void;
}) {
  const { t } = useTranslation();
  const reduceMotion = useReducedMotion();
  const [menu, setMenu] = useState<MenuAnchor>();
  const {
    attributes,
    listeners,
    setNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({
    id: item.key,
    transition: reduceMotion
      ? null
      : { duration: 160, easing: "cubic-bezier(0.23, 1, 0.32, 1)" },
  });

  const actions: (MenuAction | null)[] = [];
  if (menu) {
    if (onReload) {
      actions.push({
        id: "reload",
        label: t("plugins.views.reload"),
        run: onReload,
      });
    }
    if (onUnpin) {
      actions.push({
        id: "unpin",
        label: t("plugins.views.unpin"),
        run: onUnpin,
      });
    }
    if (onOpenSettings) {
      if (actions.length) actions.push(null);
      actions.push({
        id: "settings",
        label: t("plugins.views.pluginSettings"),
        run: onOpenSettings,
      });
    }
  }

  const badgeText = badge ? formatPluginViewBadgeCount(badge.count) : "";
  const accessibleTitle = badgeText
    ? `${item.view.title} (${badgeText})`
    : item.view.title;

  return (
    <>
      <button
        ref={setNodeRef}
        type="button"
        {...attributes}
        {...listeners}
        {...rowMenuHandlers(setMenu)}
        className={cn(
          "navigation-item",
          active && "active",
          isDragging && "navigation-item-dragging",
        )}
        style={{
          transform: CSS.Translate.toString(transform),
          transition,
        }}
        aria-label={accessibleTitle}
        title={accessibleTitle}
        onClick={onSelect}
        aria-current={active ? "page" : undefined}
      >
        <PluginViewIcon
          pluginId={item.pluginId}
          viewId={item.view.id}
          revision={item.pluginRevision}
          icon={item.view.icon}
          size={19}
        />
        <span className="navigation-item-label">{item.view.title}</span>
        {badge && (
          <span
            className={cn(
              "navigation-item-badge",
              !badgeText && "navigation-item-badge-dot",
            )}
            data-tone={badge.tone}
            aria-hidden="true"
          >
            {badgeText}
          </span>
        )}
      </button>
      {menu && actions.length > 0 && (
        <ActionContextMenu
          point={menu}
          label={item.view.title}
          actions={actions}
          onClose={(restoreFocus) => {
            setMenu(undefined);
            if (restoreFocus) menu.trigger.focus({ preventScroll: true });
          }}
        />
      )}
    </>
  );
}

const navPointerSensorOptions = { activationConstraint: { distance: 6 } };

const PrimaryNavigation = memo(function PrimaryNavigation({
  page,
  providers,
  activeHostId,
  pluginViews = [],
  pluginViewBadges,
  agentsAlert = false,
  taskAlert = false,
  settingsAlert = false,
  pendingEndorseDevices = [],
  showEndorseRailPill = false,
  onReviewPendingEndorse,
  onPreview,
  onAgents,
  onTasks,
  onAutomations,
  onSkills,
  onUsageStats,
  onSettings,
  onOpenCloudSettings,
  onOpenAccountSettings,
  onPlugins,
  onSelectPluginView,
  onReloadPluginView,
  onUnpinPluginView,
  onOpenPluginSettings,
  onReorderPluginViews,
  navigation,
}: NavigationProps & { navigation: ReturnType<typeof useNavigationSizing> }) {
  const { t } = useTranslation();
  const { preferences } = usePreferences();
  const settingsShortcut = binding(
    preferences.shortcutOverrides,
    "openSettings",
  );
  const sensors = useSensors(
    useSensor(PointerSensor, navPointerSensorOptions),
  );
  const pluginViewKeys = pluginViews.map((item) => item.key);
  const { sizing, restingWidth, width, resizing, toggle, handleProps } =
    navigation;
  return (
    <nav
      className="primary-navigation"
      aria-label={t("nav.label")}
      data-expanded={sizing.expanded}
      data-resizing={resizing}
    >
      <div className="navigation-drag-area" aria-hidden="true">
        <span className="navigation-wordmark">Lever</span>
      </div>
      <button
        className={cn("navigation-item", page === "agents" && "active")}
        aria-label={t("nav.agents")}
        title={t("nav.agents")}
        onClick={onAgents}
        aria-current={page === "agents" ? "page" : undefined}
      >
        <NavIcon name="agents" />
        <span>{t("nav.agents")}</span>
        {agentsAlert && (
          <span
            className="navigation-item-dot"
            aria-label={t("attentionInbox.sidebarLabel")}
          />
        )}
      </button>
      <button
        className={cn("navigation-item", page === "tasks" && "active")}
        aria-label={t("nav.tasks")}
        title={t("nav.tasks")}
        onPointerEnter={() => onPreview("tasks")}
        onFocus={() => onPreview("tasks")}
        onClick={onTasks}
        aria-current={page === "tasks" ? "page" : undefined}
      >
        <NavIcon name="tasks" />
        <span>{t("nav.tasks")}</span>
        {taskAlert && (
          <span
            className="navigation-item-dot"
            aria-label={t("tasks.reminder.pendingAlert")}
          />
        )}
      </button>
      <button
        className={cn("navigation-item", page === "automations" && "active")}
        aria-label={t("nav.automations")}
        title={t("nav.automations")}
        onPointerEnter={() => onPreview("automations")}
        onFocus={() => onPreview("automations")}
        onClick={onAutomations}
        aria-current={page === "automations" ? "page" : undefined}
      >
        <NavIcon name="automations" />
        <span>{t("nav.automations")}</span>
      </button>
      <button
        className={cn("navigation-item", page === "skills" && "active")}
        aria-label={t("nav.skills")}
        title={t("nav.skills")}
        onPointerEnter={() => onPreview("skills")}
        onFocus={() => onPreview("skills")}
        onClick={onSkills}
        aria-current={page === "skills" ? "page" : undefined}
      >
        <NavIcon name="skills" />
        <span>{t("nav.skills")}</span>
      </button>
      <button
        className={cn("navigation-item", page === "plugins" && "active")}
        aria-label={t("nav.plugins")}
        title={t("nav.plugins")}
        onPointerEnter={() => onPreview("plugins")}
        onFocus={() => onPreview("plugins")}
        onClick={onPlugins}
        aria-current={page === "plugins" ? "page" : undefined}
      >
        <NavIcon name="plugins" />
        <span>{t("nav.plugins")}</span>
      </button>
      {pluginViews.length > 0 && (
        <>
          <div className="navigation-divider" role="separator" />
          <div className="navigation-plugin-group">
            <DndContext
              sensors={sensors}
              collisionDetection={closestCenter}
              modifiers={[
                ({ transform }) => ({ ...transform, x: 0 }),
              ]}
              onDragEnd={({ active, over }) => {
                if (!over || active.id === over.id || !onReorderPluginViews)
                  return;
                const oldIndex = pluginViewKeys.indexOf(String(active.id));
                const newIndex = pluginViewKeys.indexOf(String(over.id));
                if (oldIndex < 0 || newIndex < 0) return;
                onReorderPluginViews(
                  arrayMove(pluginViewKeys, oldIndex, newIndex),
                );
              }}
            >
              <SortableContext
                items={pluginViewKeys}
                strategy={verticalListSortingStrategy}
              >
                {pluginViews.map((item) => (
                  <SortablePluginNavItem
                    key={item.key}
                    item={item}
                    active={page === pluginPrimaryPage(item.pluginId, item.view.id)}
                    badge={pluginViewBadges?.get(item.key)}
                    onSelect={() => onSelectPluginView?.(item)}
                    onReload={
                      onReloadPluginView
                        ? () => onReloadPluginView(item)
                        : undefined
                    }
                    onUnpin={
                      onUnpinPluginView
                        ? () => onUnpinPluginView(item)
                        : undefined
                    }
                    onOpenSettings={
                      onOpenPluginSettings
                        ? () => onOpenPluginSettings(item.pluginId)
                        : undefined
                    }
                  />
                ))}
              </SortableContext>
            </DndContext>
          </div>
        </>
      )}
      <div className="flex-1" />
      {showEndorseRailPill && pendingEndorseDevices.length > 0 && onReviewPendingEndorse && (
        <DeviceEndorsementRailPill
          count={pendingEndorseDevices.length}
          onClick={onReviewPendingEndorse}
        />
      )}
      <SubscriptionUsage
        providers={providers}
        activeHostId={activeHostId}
        onOpenUsageStats={onUsageStats}
      />
      <CloudAccountFooter
        settingsActive={page === "settings"}
        settingsAlert={settingsAlert}
        settingsAlertLabel={t("settings.updatesAvailableDot")}
        settingsLabel={t("nav.settings")}
        settingsTitle={
          settingsShortcut
            ? `${t("nav.settings")} (${formatShortcut(settingsShortcut)})`
            : t("nav.settings")
        }
        settingsShortcutLabel={
          settingsShortcut ? formatShortcut(settingsShortcut) : undefined
        }
        settingsShortcutAria={ariaShortcut(settingsShortcut)}
        settingsIcon={<NavIcon name="settings" size={15} />}
        onSettings={onSettings}
        onOpenCloudSettings={onOpenCloudSettings}
        onOpenAccountSettings={onOpenAccountSettings}
        pendingEndorseDevices={pendingEndorseDevices}
        onReviewPendingEndorse={onReviewPendingEndorse}
      />
      <div
        className="navigation-resize"
        role="separator"
        tabIndex={0}
        aria-label={t("nav.resize")}
        aria-orientation="vertical"
        aria-valuemin={ICON_RAIL_WIDTH}
        aria-valuemax={MAX}
        aria-valuenow={resizing ? Math.round(width.get()) : restingWidth}
        aria-valuetext={t(
          sizing.expanded ? "nav.expandedWidth" : "nav.collapsed",
          { width: restingWidth },
        )}
        onDoubleClick={toggle}
        {...handleProps}
      />
    </nav>
  );
});
