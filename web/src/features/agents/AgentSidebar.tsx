import type { WorkbenchOverview } from "@/components/workbench/workbenchOverview";
import { conversationIntent } from "@/features/chat/queries";
import { formatCompactTime } from "@/features/chat/messageTime";
import {
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type MouseEventHandler,
  type ReactNode,
  type RefObject,
} from "react";
import type { UseQueryResult } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import {
  ArrowDownWideNarrow,
  ChevronDown,
  CircleAlert,
  CircleHelp,
  CirclePause,
  Clock,
  Ellipsis,
  EyeOff,
  History,
  Hourglass,
  Inbox,
  Laptop,
  X,
  LoaderCircle,
  PencilLine,
  Pin,
  Plus,
  Radio,
  RotateCcw,
  Search,
} from "lucide-react";
import {
  closestCenter,
  DndContext,
  KeyboardSensor,
  rectIntersection,
  TouchSensor,
  useSensor,
  useSensors,
  type CollisionDetection,
} from "@dnd-kit/core";
import {
  SortableContext,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { MouseSensor } from "@/lib/dndSensors";
import type { Conversation } from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Toggle } from "@/components/ui/toggle";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  rowMenuHandlers,
  type MenuAnchor,
} from "@/components/ui/action-context-menu";
import {
  clearComposerDraft,
  conversationDraftKey,
  formatDraftPreview,
  useComposerDraftSummary,
} from "@/features/chat/composerDraft";
import { displayChatTitle } from "@/features/chat/conversationTitle";
import { draftChatId } from "@/features/chat/NewChat";
import {
  formatSessionWatchLabel,
  type SessionWatchSummary,
} from "@/features/chat/sessionWatchModel";
import {
  AgentSidebarMenus,
  type MenuTarget,
  type SidebarNavigation,
} from "./AgentSidebarMenus";
import {
  EraserFillIcon,
  MessageCircleFillIcon,
  TerminalFillIcon,
} from "./sidebarIcons";
import { pinId, type useRecentState } from "./useRecentState";
import type { NodeDescriptor } from "@/api/hub.gen";
import type { NodeOverview } from "@/features/nodes/nodes";
import type { RemoteOpenTarget } from "@/features/nodes/NodeDirectory";
import type {
  AgentSidebarState,
  AgentSort,
  DirectoryRow,
  useAgentOrder,
} from "./useAgentOrder";
import {
  compareSidebarEntries,
  sidebarConversationTimestamps,
  sidebarDraftTimestamps,
  type SortableSidebarEntry,
} from "./topicOrder";
import {
  autoClearRemainingDisplay,
  hasSidebarActivity,
  isConversationCleared,
  type AutoClearEvaluation,
} from "./autoClear";
import { isWorking } from "@/features/chat/RunStatus";
import { useEventCallback } from "@/hooks/useEventCallback";
import { cn } from "@/lib/utils";
import { AgentAvatar } from "./AgentAvatar";
import { RecentConversations } from "./RecentConversations";
import { PressStableList } from "./PressStableList";
import { toolTab } from "@/components/workbench/WorkspaceActions";
import {
  usePreferences,
  type AgentSidebarLayout,
  type AgentTopicSort,
} from "@/features/settings/Preferences";
import {
  ariaShortcut,
  binding,
  formatShortcut,
} from "@/features/settings/shortcuts";

type AgentView = "all" | "recent";
const clearedPageSize = 5;

// Keyboard sorting moves the active rect onto the adjacent group's edge, where
// closestCenter can skip an expanded group onto a compact single-row neighbor.
const sidebarCollisionDetection: CollisionDetection = (args) => {
  if (!args.pointerCoordinates) {
    const hits = rectIntersection(args);
    if (hits.length) return hits;
  }
  return closestCenter(args);
};

function formatAutoClearWarning(
  evaluation: AutoClearEvaluation | undefined,
  t: TFunction,
): string | undefined {
  if (evaluation?.phase !== "warning" || evaluation.remainingMs === undefined) {
    return undefined;
  }
  const display = autoClearRemainingDisplay(evaluation.remainingMs);
  if (display.unit === "soon") return t("agents.autoClearWarningSoon");
  if (display.unit === "hours") {
    return t("agents.autoClearWarningHours", { count: display.count });
  }
  return t("agents.autoClearWarningDays", { count: display.count });
}

function formatClearedTime(timestamp: number, locale: string) {
  return formatCompactTime(timestamp, locale);
}

const SidebarListPanel = memo(
  function SidebarListPanel({
    value,
    active,
    panelRef,
    children,
  }: {
    value: AgentView;
    active: boolean;
    panelRef?: RefObject<HTMLDivElement | null>;
    children: () => ReactNode;
  }) {
    const [visited, setVisited] = useState(active);
    if (active && !visited) setVisited(true);
    return (
      <TabsContent
        ref={panelRef}
        value={value}
        forceMount
        hidden={!active}
        className="agent-list"
      >
        {(active || visited) && children()}
      </TabsContent>
    );
  },
  (previous, next) =>
    previous.value === next.value && !previous.active && !next.active,
);

function groupBy<T>(items: T[], key: (item: T) => string) {
  const groups = new Map<string, T[]>();
  for (const item of items) {
    const id = key(item);
    const group = groups.get(id);
    if (group) group.push(item);
    else groups.set(id, [item]);
  }
  return groups;
}

export type OpenDevice = (
  node: NodeDescriptor | undefined,
  target: RemoteOpenTarget,
) => void;

export function AgentSidebar({
  overview,
  nodes,
  nodeFilter,
  setNodeFilter,
  onOpenDevice: openDevice,
  sidebarState,
  connectionControl,
  hubSwitchDevice,
  activity,
  ordering: { agents, rows, sort, setSort, moveAgent, activeId },
  recent,
  draftKeys,
  draftActivity,
  selected,
  readCursors,
  selectedSessionId,
  selectedDraftKey,
  visible,
  autoClearWarnings,
  sessionWatchesBySession,
  revealClearedNonce,
  onInteractingChange,
  markRead,
  onSearch,
  onCreate,
  onChoose,
  onPreview,
  attentionCount = 0,
  attentionOpen = false,
  onOpenAttention,
  ...navigation
}: SidebarNavigation & {
  nodes: NodeOverview[];
  nodeFilter: string;
  setNodeFilter: (id: string) => void;
  onOpenDevice: OpenDevice;
  sidebarState?: AgentSidebarState;
  connectionControl?: ReactNode;
  hubSwitchDevice?: (nodeId: string) => void;
  overview: UseQueryResult<WorkbenchOverview>;
  activity?: WorkbenchOverview;
  ordering: ReturnType<typeof useAgentOrder>;
  recent: ReturnType<typeof useRecentState>;
  draftKeys: ReadonlySet<string>;
  draftActivity?: ReadonlyMap<string, number>;
  selected: string;
  readCursors: Record<string, number>;
  selectedSessionId?: string;
  selectedDraftKey?: string;
  visible: boolean;
  autoClearWarnings?: ReadonlyMap<string, AutoClearEvaluation>;
  sessionWatchesBySession?: ReadonlyMap<string, SessionWatchSummary>;
  revealClearedNonce?: number;
  onInteractingChange?: (interacting: boolean) => void;
  markRead: (items: Conversation[]) => void;
  onSearch: MouseEventHandler<HTMLButtonElement>;
  onCreate?: () => void;
  onChoose: (id: string) => void;
  onPreview: (id: string) => void;
  attentionCount?: number;
  attentionOpen?: boolean;
  onOpenAttention?: (agentId?: string) => void;
}) {
  const { t, i18n } = useTranslation();
  const { onShared, onOpen, onChat, onOpenChat, onNewChat } = navigation;
  const onConversation = useEventCallback(navigation.onConversation);
  const onOpenDevice = useEventCallback(openDevice);
  const [menu, setMenu] = useState<{
    anchor: MenuAnchor;
    target: MenuTarget;
  }>();
  const openMenu = useCallback(
    (anchor: MenuAnchor, target: MenuTarget) => setMenu({ anchor, target }),
    [],
  );
  const { preferences, updatePreferences } = usePreferences();
  const searchShortcut = binding(preferences.shortcutOverrides, "search");
  const [filter, setFilter] = useState<AgentView>(() =>
    localStorage.getItem("lever:agent-view") === "recent" ? "recent" : "all",
  );
  const [showCleared, setShowCleared] = useState(false);
  const [clearedLimits, setClearedLimits] = useState<Record<string, number>>(
    {},
  );
  const [mutedCleared, setMutedCleared] = useState<Record<string, boolean>>({});
  const [lensCollapsed, setLensCollapsed] = useState<Record<string, boolean>>(
    {},
  );
  const [pointerInside, setPointerInside] = useState(false);
  const [focusInside, setFocusInside] = useState(false);
  const lastRevealClearedRef = useRef(revealClearedNonce ?? 0);
  const sidebarRef = useRef<HTMLDivElement>(null);
  const allPanelRef = useRef<HTMLDivElement>(null);
  const clearedToggleRef = useRef<HTMLButtonElement>(null);
  const pendingScrollAnchorRef = useRef<{
    agentId: string;
    offset: number | null;
    revealGroup: boolean;
  } | null>(null);
  const { chats, runs, conversations, requests } = activity ?? {};

  const sidebarItems = useMemo(() => {
    const agentsById = new Map(agents.map((agent) => [agent.id, agent]));
    const chatsById = new Map(chats?.map((chat) => [chat.id, chat]));
    const chatsByAgent = groupBy(chats ?? [], (chat) => chat.agentId);
    const runsByAgent = groupBy(runs ?? [], (run) => run.agentId);
    const runsBySession = groupBy(runs ?? [], (run) => run.sessionId);
    const activityByAgent = groupBy(
      conversations ?? [],
      (item) => item.agentId,
    );
    const pendingSessions = new Set(
      requests?.map((request) => request.sessionId),
    );
    const pinOrder = new Map(
      recent.pins.map((pin, index) => [pinId(pin), index]),
    );
    const unpinnedIndex = recent.pins.length;
    const mainChats = new Set<string>();
    const conversationItems = (conversations ?? []).flatMap((conversation) => {
      const agent = agentsById.get(conversation.agentId);
      const chat = chatsById.get(conversation.chatId);
      if (!agent || agent.archived || !chat) return [];
      if (conversation.kind === "main") mainChats.add(conversation.chatId);
      const title =
        conversation.kind === "main"
          ? displayChatTitle(chat, t)
          : conversation.title || t("chat.topic");
      const unread =
        conversation.unreadSequence > (readCursors[conversation.id] ?? 0);
      const sessionRuns = runsBySession.get(conversation.id);
      const run =
        sessionRuns?.find(
          (run) => run.status !== "queued" && run.status !== "paused",
        ) ?? sessionRuns?.find((run) => run.waiting);
      const pending = pendingSessions.has(conversation.id);
      const draftKey = conversationDraftKey(conversation);
      const hasDraft = draftKeys.has(draftKey);
      const pinIndex =
        conversation.kind === "topic"
          ? pinOrder.get(conversation.id)
          : undefined;
      const watchSummary = sessionWatchesBySession?.get(conversation.id);
      const hasActiveWatch = Boolean(watchSummary?.hasActive);
      const readAndIdle =
        !unread && !run && !pending && !hasDraft && !hasActiveWatch;
      return [
        {
          conversation,
          agent,
          chat,
          title,
          unread,
          run,
          pending,
          draftKey,
          hasDraft,
          watchSummary,
          hasActiveWatch,
          pinIndex,
          readAndIdle,
          canClear: readAndIdle && pinIndex === undefined,
        },
      ];
    });
    const activityItems = conversationItems.filter(
      ({
        conversation,
        unread,
        run,
        pending,
        hasDraft,
        hasActiveWatch,
        pinIndex,
      }) =>
        pinIndex !== undefined ||
        unread ||
        run ||
        pending ||
        hasDraft ||
        hasActiveWatch ||
        (hasSidebarActivity(conversation) &&
          !isConversationCleared(
            conversation,
            recent.cleared[conversation.id],
          )),
    );
    const itemsByAgent = groupBy(activityItems, ({ agent }) => agent.id);
    // Clear records cover the activity seen at the time, until new work arrives.
    const cleared = conversationItems
      .filter(
        ({ readAndIdle, pinIndex, conversation }) =>
          readAndIdle &&
          pinIndex === undefined &&
          isConversationCleared(conversation, recent.cleared[conversation.id]),
      )
      .map((item) => ({
        ...item,
        lastActivity: Math.max(
          Date.parse(item.conversation.messageAt || item.chat.updatedAt) || 0,
          Date.parse(item.conversation.finishedAt ?? "") || 0,
        ),
      }))
      .sort((a, b) => b.lastActivity - a.lastActivity);
    const clearedByAgent = groupBy(cleared, ({ agent }) => agent.id);
    type SidebarChildEntry =
      | {
          kind: "conversation";
          item: (typeof conversationItems)[number];
          sort: SortableSidebarEntry;
        }
      | {
          kind: "draft";
          draftKey: string;
          agentId: string;
          chatId?: string;
          title: string;
          sort: SortableSidebarEntry;
        };
    const all = agents
      .filter((agent) => !agent.archived)
      .map((agent) => {
        const agentChats = chatsByAgent.get(agent.id) ?? [];
        const agentRuns = runsByAgent.get(agent.id) ?? [];
        const agentActivity = activityByAgent.get(agent.id) ?? [];
        const agentConversations = itemsByAgent.get(agent.id) ?? [];
        const entries: SidebarChildEntry[] = agentConversations.map((item) => ({
          kind: "conversation",
          item,
          sort: {
            id: item.conversation.id,
            pinIndex: item.pinIndex,
            ...sidebarConversationTimestamps(
              item.conversation,
              item.chat,
              item.hasDraft ? draftActivity?.get(item.draftKey) : undefined,
            ),
          },
        }));
        let standaloneDraftCount = 0;
        const newChatDraftKey = draftChatId(agent.id);
        if (draftKeys.has(newChatDraftKey)) {
          standaloneDraftCount += 1;
          entries.push({
            kind: "draft",
            draftKey: newChatDraftKey,
            agentId: agent.id,
            title: t("workspace.newChat"),
            sort: {
              id: newChatDraftKey,
              ...sidebarDraftTimestamps(
                undefined,
                draftActivity?.get(newChatDraftKey),
              ),
            },
          });
        }
        for (const chat of agentChats) {
          if (!mainChats.has(chat.id) && draftKeys.has(chat.id)) {
            standaloneDraftCount += 1;
            entries.push({
              kind: "draft",
              draftKey: chat.id,
              agentId: agent.id,
              chatId: chat.id,
              title: displayChatTitle(chat, t),
              sort: {
                id: chat.id,
                ...sidebarDraftTimestamps(chat, draftActivity?.get(chat.id)),
              },
            });
          }
        }
        // Show pinned topics first, then sort conversations and Chat drafts together.
        entries.sort((a, b) =>
          compareSidebarEntries(
            a.sort,
            b.sort,
            preferences.agentTopicSort,
            unpinnedIndex,
          ),
        );
        const draftCount =
          agentConversations.filter(({ hasDraft }) => hasDraft).length +
          standaloneDraftCount;
        const watchCount = agentConversations.filter(
          ({ hasActiveWatch }) => hasActiveWatch,
        ).length;
        return {
          agent,
          chats: agentChats,
          conversations: agentConversations,
          entries,
          draftCount,
          watchCount,
          cleared: clearedByAgent.get(agent.id) ?? [],
          clearable: agentConversations
            .filter(({ canClear }) => canClear)
            .map(({ conversation }) => conversation),
          unread: agentActivity.some(
            (item) => item.unreadSequence > (readCursors[item.id] ?? 0),
          ),
          waiting: agentRuns.filter(
            (run) =>
              run.status === "waiting_user" ||
              run.status === "unknown" ||
              run.waitingBlocked,
          ).length,
          working: agentRuns.filter(
            (run) =>
              isWorking(run.status) || (run.waiting && !run.waitingBlocked),
          ).length,
        };
      });
    return { all, totalCleared: cleared.length };
  }, [
    agents,
    chats,
    runs,
    conversations,
    requests,
    readCursors,
    recent.cleared,
    recent.pins,
    draftKeys,
    draftActivity,
    sessionWatchesBySession,
    preferences.agentTopicSort,
    t,
  ]);

  const showingCleared =
    filter === "all" && showCleared && sidebarItems.totalCleared > 0;
  const interacting =
    visible &&
    (pointerInside || focusInside || Boolean(menu) || showingCleared);

  useEffect(() => {
    onInteractingChange?.(interacting);
  }, [interacting, onInteractingChange]);
  useEffect(() => () => onInteractingChange?.(false), [onInteractingChange]);
  useEffect(() => {
    if (
      !revealClearedNonce ||
      revealClearedNonce === lastRevealClearedRef.current
    )
      return;
    lastRevealClearedRef.current = revealClearedNonce;
    setFilter("all");
    setShowCleared(true);
    setMutedCleared({});
    setLensCollapsed({});
  }, [revealClearedNonce]);

  const captureScrollAnchor = useCallback(
    (agentId: string | undefined, revealGroup: boolean) => {
      if (!agentId) return;
      const panel = allPanelRef.current;
      if (!panel) return;
      const header = panel.querySelector<HTMLElement>(
        `[data-agent-id="${globalThis.CSS.escape(agentId)}"] > .agent-contact`,
      );
      if (!header) return;
      const panelRect = panel.getBoundingClientRect();
      const headerRect = header.getBoundingClientRect();
      const visibleInPanel =
        headerRect.bottom > panelRect.top && headerRect.top < panelRect.bottom;
      pendingScrollAnchorRef.current = {
        agentId,
        offset: visibleInPanel ? headerRect.top - panelRect.top : null,
        revealGroup,
      };
    },
    [],
  );

  useLayoutEffect(() => {
    const anchor = pendingScrollAnchorRef.current;
    if (!anchor) return;
    pendingScrollAnchorRef.current = null;
    const panel = allPanelRef.current;
    if (!panel || panel.hidden) return;
    const group = panel.querySelector<HTMLElement>(
      `[data-agent-id="${globalThis.CSS.escape(anchor.agentId)}"]`,
    );
    const header = group?.querySelector<HTMLElement>(":scope > .agent-contact");
    if (!group || !header) return;
    const panelRect = panel.getBoundingClientRect();
    const headerRect = header.getBoundingClientRect();
    const padding = 8;
    if (anchor.offset !== null) {
      panel.scrollTop += headerRect.top - panelRect.top - anchor.offset;
    } else {
      panel.scrollTop += headerRect.top - panelRect.top - padding;
    }
    if (anchor.revealGroup) {
      const nextHeaderRect = header.getBoundingClientRect();
      const groupRect = group.getBoundingClientRect();
      const overflowBottom = groupRect.bottom - (panelRect.bottom - padding);
      const headroomTop = nextHeaderRect.top - (panelRect.top + padding);
      if (overflowBottom > 0 && headroomTop > 0) {
        panel.scrollTop += Math.min(overflowBottom, headroomTop);
      }
    }
  }, [showingCleared, mutedCleared, lensCollapsed]);

  const closeClearedLens = useCallback(
    (restoreFocus = false, anchorAgentId?: string) => {
      captureScrollAnchor(anchorAgentId ?? selected, false);
      setShowCleared(false);
      setClearedLimits({});
      setMutedCleared({});
      setLensCollapsed({});
      if (restoreFocus) {
        requestAnimationFrame(() =>
          clearedToggleRef.current?.focus({ preventScroll: true }),
        );
      }
    },
    [captureScrollAnchor, selected],
  );

  const toggleClearedLens = useCallback(
    (next: boolean) => {
      if (next) {
        captureScrollAnchor(selected, true);
        setShowCleared(true);
      } else {
        closeClearedLens();
      }
    },
    [captureScrollAnchor, closeClearedLens, selected],
  );

  const revealAgentCleared = useCallback(
    (agentId: string) => {
      captureScrollAnchor(agentId, true);
      setFilter("all");
      setShowCleared(true);
      setMutedCleared((current) =>
        current[agentId] ? { ...current, [agentId]: false } : current,
      );
      setLensCollapsed((current) =>
        current[agentId] ? { ...current, [agentId]: false } : current,
      );
    },
    [captureScrollAnchor],
  );

  function selectView(view: AgentView) {
    if (view === filter) return;
    setFilter(view);
    if (view !== "all" && showCleared) closeClearedLens();
  }
  useEffect(() => localStorage.setItem("lever:agent-view", filter), [filter]);

  useEffect(() => {
    if (!visible || !showingCleared) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (
        event.key !== "Escape" ||
        event.defaultPrevented ||
        menu ||
        document.querySelector(
          '[role="dialog"], [role="menu"], [role="listbox"]',
        )
      ) {
        return;
      }
      const target = event.target as HTMLElement | null;
      if (
        target?.closest(
          'input, textarea, [contenteditable="true"], [role="textbox"]',
        )
      ) {
        return;
      }
      event.preventDefault();
      const focusInsideSidebar =
        sidebarRef.current?.contains(document.activeElement) ?? false;
      closeClearedLens(focusInsideSidebar);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [visible, showingCleared, menu, closeClearedLens]);

  const restoreConversation = useEventCallback(
    (id: string, agentId?: string) => {
      const fromClearedBlock =
        document.activeElement?.closest(".agent-cleared-block") !== null;
      const lastCleared = sidebarItems.totalCleared <= 1;
      recent.restoreConversation(id);
      if (lastCleared) {
        closeClearedLens(fromClearedBlock, agentId);
        return;
      }
      if (fromClearedBlock) {
        requestAnimationFrame(() => {
          const target =
            sidebarRef.current?.querySelector<HTMLButtonElement>(
              `[data-session-id="${globalThis.CSS.escape(id)}"]`,
            ) ??
            (agentId
              ? sidebarRef.current?.querySelector<HTMLButtonElement>(
                  `[data-agent-id="${globalThis.CSS.escape(agentId)}"] .agent-select`,
                )
              : null) ??
            clearedToggleRef.current;
          target?.focus({ preventScroll: true });
        });
      }
    },
  );

  function unpinConversation(id: string, trigger: HTMLButtonElement) {
    if (trigger.matches(":focus-visible")) {
      const row = trigger.parentElement;
      const group = trigger.closest(".agent-group");
      requestAnimationFrame(() => {
        const target = row?.isConnected
          ? row.querySelector<HTMLButtonElement>(".agent-activity-item")
          : group?.querySelector<HTMLButtonElement>(".agent-select");
        target?.focus({ preventScroll: true });
      });
    }
    recent.setPinned(id, false);
  }

  const discardDraft = useEventCallback((key: string, agentId?: string) => {
    clearComposerDraft(key);
    requestAnimationFrame(() => {
      const active = document.activeElement;
      if (
        active &&
        active !== document.body &&
        sidebarRef.current?.contains(active)
      )
        return;
      const target =
        sidebarRef.current?.querySelector<HTMLButtonElement>(
          `.agent-list:not([hidden]) [data-draft-key="${globalThis.CSS.escape(key)}"]`,
        ) ??
        (agentId
          ? sidebarRef.current?.querySelector<HTMLButtonElement>(
              `.agent-list:not([hidden]) [data-agent-id="${globalThis.CSS.escape(agentId)}"] .agent-select`,
            )
          : null);
      target?.focus({ preventScroll: true });
    });
  });

  const handleActivityAction = useEventCallback(
    (
      conversation: Conversation,
      pinned: boolean,
      trigger: HTMLButtonElement,
    ) => {
      if (pinned) unpinConversation(conversation.id, trigger);
      else recent.clearConversations([conversation]);
    },
  );

  const devices =
    nodes.length > (hubSwitchDevice ? 1 : 0)
      ? [
          { id: "all", name: t("hub.devices.filterAll") },
          ...(hubSwitchDevice
            ? []
            : [{ id: "local", name: t("common.local") }]),
          ...nodes.map(({ node }) => ({
            id: node.nodeId,
            name: node.name,
            offline: !node.online,
          })),
        ]
      : [];
  const scope = devices.find((device) => device.id === nodeFilter);
  const filtered = scope && scope.id !== "all" ? scope : undefined;
  const visibleRows = useMemo(
    () =>
      rows.filter(
        (row) =>
          !row.agent.archived &&
          (!filtered || (row.node?.nodeId ?? "local") === filtered.id),
      ),
    [rows, filtered?.id],
  );
  const showActive = !filtered || filtered.id === activeId;
  const menuLabel = t(devices.length ? "agents.sortFilter" : "agents.sort");
  const hasDevices = devices.length > 0;
  const scrollKey = filter + "/" + nodeFilter;
  useLayoutEffect(() => {
    if (!sidebarState || !visible || !hasDevices || overview.isPending) return;
    const panel = sidebarRef.current?.querySelector<HTMLElement>(
      ".agent-list:not([hidden])",
    );
    if (!panel) return;
    panel.scrollTop = sidebarState.scroll.get(scrollKey) ?? 0;
    return () => {
      sidebarState.scroll.set(scrollKey, panel.scrollTop);
    };
  }, [sidebarState, visible, scrollKey, overview.isPending, hasDevices]);

  const sensors = useSensors(
    // Only deliberate vertical movement should reorder this list; ignore click jitter.
    useSensor(MouseSensor, { activationConstraint: { distance: { y: 10 } } }),
    useSensor(TouchSensor, {
      activationConstraint: { delay: 200, tolerance: 5 },
    }),
    useSensor(KeyboardSensor, {
      coordinateGetter: sortableKeyboardCoordinates,
    }),
  );

  return (
    <Tabs
      ref={sidebarRef}
      className="agent-sidebar-content gap-0"
      value={filter}
      onValueChange={(value) => selectView(value as AgentView)}
      onPointerEnter={() => setPointerInside(true)}
      onPointerLeave={() => setPointerInside(false)}
      onFocusCapture={() => setFocusInside(true)}
      onBlurCapture={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
          setFocusInside(false);
        }
      }}
    >
      <div className="sidebar-heading">
        <h1>{t("nav.agents")}</h1>
        {onCreate && (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={t("agents.create")}
            onClick={onCreate}
          >
            <Plus size={18} />
          </Button>
        )}
      </div>
      <Button
        variant="outline"
        size="sm"
        className="sidebar-search-control mx-(--sidebar-gutter) mt-3 mb-2 justify-start text-muted-foreground"
        aria-label={t("conversationSearch.title")}
        aria-haspopup="dialog"
        aria-keyshortcuts={ariaShortcut(searchShortcut)}
        disabled={!overview.data}
        onClick={onSearch}
      >
        <Search data-icon="inline-start" />
        <span>{t("conversationSearch.trigger")}</span>
        {searchShortcut && (
          <kbd
            aria-hidden="true"
            className="ml-auto shrink-0 rounded bg-muted px-1.5 py-0.5 font-sans text-xs leading-none"
          >
            {formatShortcut(searchShortcut)}
          </kbd>
        )}
      </Button>
      {connectionControl}
      {onOpenAttention && (attentionCount > 0 || attentionOpen) && (
        <div className="sidebar-attention-wrap">
          <button
            type="button"
            className="sidebar-attention-row"
            aria-current={attentionOpen ? "page" : undefined}
            title={t("attentionInbox.sidebarHint")}
            onClick={() => onOpenAttention()}
          >
            <Inbox className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
            <span className="truncate">{t("attentionInbox.sidebarLabel")}</span>
            <span
              className="sidebar-attention-count"
              data-zero={attentionCount === 0 ? "true" : undefined}
            >
              {attentionCount}
            </span>
          </button>
        </div>
      )}
      <div className="sidebar-filters">
        <TabsList variant="line" aria-label={t("agents.views")}>
          <TabsTrigger value="all">{t("agents.all")}</TabsTrigger>
          <TabsTrigger value="recent">{t("agents.recent")}</TabsTrigger>
        </TabsList>
        {(filter === "all" || !!devices.length) && (
          <div className="sidebar-filter-actions min-w-0">
            {filtered && (
              <Button
                size="xs"
                variant="secondary"
                className="min-w-0 max-w-24"
                title={filtered.name}
                aria-label={t("hub.devices.filterAll")}
                onClick={() => setNodeFilter("all")}
              >
                <span className="truncate">{filtered.name}</span>
                <X className="size-3" />
              </Button>
            )}
            <DropdownMenu modal={false}>
              <DropdownMenuTrigger asChild>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  aria-label={menuLabel}
                  title={menuLabel}
                >
                  <ArrowDownWideNarrow />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="min-w-44">
                {!!devices.length && (
                  <>
                    <DropdownMenuLabel>
                      {t("hub.nav.devices")}
                    </DropdownMenuLabel>
                    <DropdownMenuRadioGroup
                      value={scope?.id ?? "all"}
                      onValueChange={setNodeFilter}
                    >
                      {devices.map((device) => (
                        <DropdownMenuRadioItem
                          key={device.id}
                          value={device.id}
                        >
                          <span
                            className="max-w-52 truncate"
                            title={device.name}
                          >
                            {device.name}
                          </span>
                          {"offline" in device && device.offline && (
                            <span className="text-xs text-muted-foreground">
                              {t("hub.device.status.offline")}
                            </span>
                          )}
                        </DropdownMenuRadioItem>
                      ))}
                    </DropdownMenuRadioGroup>
                    {filter === "all" && <DropdownMenuSeparator />}
                  </>
                )}
                {filter === "all" && (
                  <>
                    <DropdownMenuLabel>{t("agents.sort")}</DropdownMenuLabel>
                    <DropdownMenuRadioGroup
                      value={sort}
                      onValueChange={(value) => setSort(value as AgentSort)}
                    >
                      <DropdownMenuRadioItem value="recent">
                        {t("agents.sortRecent")}
                      </DropdownMenuRadioItem>
                      <DropdownMenuRadioItem value="name">
                        {t("agents.sortName")}
                      </DropdownMenuRadioItem>
                      <DropdownMenuRadioItem value="manual">
                        {t("agents.sortManual")}
                      </DropdownMenuRadioItem>
                    </DropdownMenuRadioGroup>
                    <DropdownMenuSeparator />
                    <DropdownMenuLabel>
                      {t("agents.topicSort")}
                    </DropdownMenuLabel>
                    <DropdownMenuRadioGroup
                      value={preferences.agentTopicSort}
                      onValueChange={(value) =>
                        updatePreferences({
                          agentTopicSort: value as AgentTopicSort,
                        })
                      }
                    >
                      <DropdownMenuRadioItem value="created-asc">
                        {t("agents.topicSortCreatedAsc")}
                      </DropdownMenuRadioItem>
                      <DropdownMenuRadioItem value="created-desc">
                        {t("agents.topicSortCreatedDesc")}
                      </DropdownMenuRadioItem>
                      <DropdownMenuRadioItem value="recent">
                        {t("agents.topicSortRecent")}
                      </DropdownMenuRadioItem>
                    </DropdownMenuRadioGroup>
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
            {filter === "all" && showActive && (
              <Toggle
                ref={clearedToggleRef}
                size="sm"
                className="size-7 min-w-0 p-0 text-muted-foreground data-[state=on]:text-foreground"
                pressed={showingCleared}
                disabled={!sidebarItems.totalCleared && !showingCleared}
                aria-label={t("agents.showClearedConversations")}
                title={t(
                  showingCleared
                    ? "agents.hideClearedConversations"
                    : "agents.showClearedConversations",
                )}
                onPressedChange={toggleClearedLens}
              >
                <History className="size-4" aria-hidden="true" />
              </Toggle>
            )}
          </div>
        )}
      </div>
      <SidebarListPanel value="recent" active={filter === "recent"}>
        {() => (
          <RecentConversations
            rows={visibleRows}
            showActive={showActive}
            onOpenDevice={onOpenDevice}
            overview={activity}
            visible={visible && filter === "recent"}
            selected={selectedSessionId}
            selectedDraftKey={selectedDraftKey}
            draftKeys={draftKeys}
            draftActivity={draftActivity}
            readCursors={readCursors}
            sessionWatchesBySession={sessionWatchesBySession}
            recent={recent}
            onMenu={openMenu}
            onConversation={onConversation}
            onOpenChat={onOpenChat}
            onNewChat={onNewChat}
            onShared={onShared}
          />
        )}
      </SidebarListPanel>
      <SidebarListPanel
        value="all"
        active={filter === "all"}
        panelRef={allPanelRef}
      >
        {renderDirectory}
      </SidebarListPanel>
      <AgentSidebarMenus
        menu={menu}
        close={() => setMenu(undefined)}
        navigation={navigation}
        overview={overview.data}
        sessionWatchesBySession={sessionWatchesBySession}
        recent={recent}
        readCursors={readCursors}
        markRead={markRead}
        clear={recent.clearConversations}
        restore={restoreConversation}
        revealCleared={revealAgentCleared}
        discardDraft={discardDraft}
      />
    </Tabs>
  );

  function renderDirectory() {
    const activeById = new Map(
      sidebarItems.all.map((item) => [item.agent.id, item]),
    );
    return (
      <PressStableList>
        {overview.isPending && !visibleRows.length && <Loading />}
        {showActive && overview.error && (
          <ErrorNotice
            error={overview.error}
            retry={() => void overview.refetch()}
          />
        )}
        <DndContext
          sensors={sensors}
          collisionDetection={sidebarCollisionDetection}
          accessibility={{
            screenReaderInstructions: {
              draggable: t("agents.dragInstructions"),
            },
          }}
          onDragEnd={({ active, over }) => {
            if (over)
              moveAgent(String(active.id), String(over.id), visibleRows);
          }}
        >
          <SortableContext
            items={visibleRows.map((row) => row.key)}
            strategy={verticalListSortingStrategy}
          >
            {visibleRows.map((row) => {
              const shared = {
                row,
                layout: preferences.agentSidebarLayout,
                defaultExpanded: preferences.expandAgentActivity,
                expansion: hasDevices ? sidebarState?.expanded : undefined,
              };
              if (row.snapshot)
                return (
                  <SnapshotAgent
                    key={row.key}
                    {...shared}
                    topicSort={preferences.agentTopicSort}
                    onOpenDevice={onOpenDevice}
                    onPendingClick={
                      onOpenAttention ? () => onOpenAttention(row.agent.id) : undefined
                    }
                    selected={!attentionOpen && selected === row.key && !!row.node}
                  />
                );
              const item = activeById.get(row.agent.id);
              if (!item) return null;
              const {
                agent,
                chats,
                unread,
                waiting,
                working,
                conversations,
                entries,
                draftCount,
                watchCount,
                cleared,
                clearable: agentClearable,
              } = item;
              const lensActive = showingCleared && cleared.length > 0;
              const muted = !!mutedCleared[agent.id];
              const limit = clearedLimits[agent.id] ?? clearedPageSize;
              const visibleCleared =
                lensActive && !muted ? cleared.slice(0, limit) : [];
              const remainingCleared = Math.max(
                0,
                cleared.length - visibleCleared.length,
              );
              const hasActive = entries.length > 0;
              const hasChildren = hasActive || lensActive;
              return (
                <AgentRow
                  key={row.key}
                  {...shared}
                  selected={!attentionOpen && selected === agent.id}
                  onPendingClick={
                    onOpenAttention ? () => onOpenAttention(agent.id) : undefined
                  }
                  open={lensActive ? !lensCollapsed[agent.id] : undefined}
                  onOpenChange={
                    lensActive
                      ? (expanded) =>
                          setLensCollapsed((current) => ({
                            ...current,
                            [agent.id]: !expanded,
                          }))
                      : undefined
                  }
                  clearedOnly={!hasActive && lensActive}
                  onMenu={(anchor) =>
                    openMenu(anchor, {
                      kind: "agent",
                      agent,
                      hasChats: chats.length > 0,
                      unread: conversations
                        .filter((item) => item.unread)
                        .map((item) => item.conversation),
                      clearable: agentClearable,
                      clearedCount: cleared.length,
                    })
                  }
                  onChoose={() => onChoose(agent.id)}
                  onPreview={() => onPreview(agent.id)}
                  onProfile={() => onOpen(toolTab("profile"), agent.id)}
                  onChat={() => onChat(agent)}
                  onTerminal={() => onOpen(toolTab("terminal"), agent.id)}
                  onClear={
                    agentClearable.length > 0
                      ? () => recent.clearConversations(agentClearable)
                      : undefined
                  }
                  unread={unread}
                  waiting={waiting}
                  working={working}
                  draftCount={draftCount}
                  watchCount={watchCount}
                >
                  {hasChildren && (
                    <>
                      {entries.map((entry) =>
                        entry.kind === "draft" ? (
                          <AgentDraftRow
                            key={entry.draftKey}
                            t={t}
                            draftKey={entry.draftKey}
                            agentId={entry.agentId}
                            chatId={entry.chatId}
                            title={entry.title}
                            selected={selectedDraftKey === entry.draftKey}
                            onOpenChat={onOpenChat}
                            onNewChat={onNewChat}
                            openMenu={openMenu}
                          />
                        ) : (
                          <AgentActivityRow
                            key={entry.item.conversation.id}
                            t={t}
                            conversation={entry.item.conversation}
                            chatTitle={entry.item.chat.title}
                            title={entry.item.title}
                            unread={entry.item.unread}
                            draftKey={entry.item.draftKey}
                            hasDraft={entry.item.hasDraft}
                            watchSummary={entry.item.watchSummary}
                            runStatus={
                              entry.item.run?.waiting
                                ? entry.item.run.waitingBlocked
                                  ? "waiting_blocked"
                                  : "waiting"
                                : entry.item.run?.status
                            }
                            pending={entry.item.pending}
                            pinned={entry.item.pinIndex !== undefined}
                            canClear={entry.item.canClear}
                            autoClearNotice={formatAutoClearWarning(
                              autoClearWarnings?.get(
                                entry.item.conversation.id,
                              ),
                              t,
                            )}
                            selected={
                              selectedSessionId === entry.item.conversation.id
                            }
                            onConversation={onConversation}
                            openMenu={openMenu}
                            onAction={handleActivityAction}
                          />
                        ),
                      )}
                      {lensActive &&
                        (muted ? (
                          <li>
                            <button
                              type="button"
                              className="agent-cleared-muted-bar"
                              onClick={() =>
                                setMutedCleared((current) => ({
                                  ...current,
                                  [agent.id]: false,
                                }))
                              }
                            >
                              <span className="truncate tabular-nums">
                                {t("agents.clearedHiddenCount", {
                                  count: cleared.length,
                                })}
                              </span>
                              <span className="shrink-0">
                                {t("settings.expanded")}
                              </span>
                            </button>
                          </li>
                        ) : (
                          <li
                            className={cn(
                              "agent-cleared-block",
                              !hasActive && "no-active-above",
                            )}
                          >
                            <div className="agent-cleared-header">
                              <span className="truncate tabular-nums">
                                {t("agents.clearedGroupCount", {
                                  shown: visibleCleared.length,
                                  total: cleared.length,
                                })}
                              </span>
                              <button
                                type="button"
                                className="agent-cleared-mute"
                                aria-label={t("agents.hideAgentCleared", {
                                  name: agent.name,
                                })}
                                title={t("agents.hideAgentCleared", {
                                  name: agent.name,
                                })}
                                onClick={() =>
                                  setMutedCleared((current) => ({
                                    ...current,
                                    [agent.id]: true,
                                  }))
                                }
                              >
                                <EyeOff aria-hidden="true" />
                                <span>{t("agents.hideCleared")}</span>
                              </button>
                            </div>
                            <ul className="agent-cleared-list">
                              {visibleCleared.map(
                                ({
                                  conversation,
                                  chat,
                                  title,
                                  watchSummary,
                                  lastActivity,
                                }) => (
                                  <AgentClearedRow
                                    key={conversation.id}
                                    t={t}
                                    locale={i18n.language}
                                    conversation={conversation}
                                    chatTitle={displayChatTitle(chat, t)}
                                    title={title}
                                    watchSummary={watchSummary}
                                    lastActivity={lastActivity}
                                    selected={
                                      selectedSessionId === conversation.id
                                    }
                                    onConversation={onConversation}
                                    openMenu={openMenu}
                                    onRestore={restoreConversation}
                                  />
                                ),
                              )}
                            </ul>
                            {remainingCleared > 0 && (
                              <Button
                                type="button"
                                variant="ghost"
                                size="xs"
                                className="agent-cleared-more"
                                aria-label={t(
                                  "agents.showMoreClearedConversations",
                                )}
                                onClick={(event) => {
                                  const list = event.currentTarget
                                    .closest(".agent-cleared-block")
                                    ?.querySelector(".agent-cleared-list");
                                  setClearedLimits((current) => ({
                                    ...current,
                                    [agent.id]: limit + clearedPageSize,
                                  }));
                                  requestAnimationFrame(() =>
                                    list?.children
                                      .item(limit)
                                      ?.querySelector<HTMLButtonElement>(
                                        "button",
                                      )
                                      ?.focus({ preventScroll: true }),
                                  );
                                }}
                              >
                                <Plus
                                  className="size-3 shrink-0"
                                  aria-hidden="true"
                                />
                                <span>
                                  {t("agents.showMoreClearedConversations")}
                                </span>
                                <span
                                  aria-hidden="true"
                                  className="ms-auto tabular-nums text-[11px] opacity-75"
                                >
                                  {t("agents.clearedRemaining", {
                                    count: remainingCleared,
                                  })}
                                </span>
                              </Button>
                            )}
                          </li>
                        ))}
                    </>
                  )}
                </AgentRow>
              );
            })}
          </SortableContext>
        </DndContext>
        {!overview.isPending &&
          !visibleRows.length &&
          (filtered && hubSwitchDevice && filtered.id !== activeId ? (
            <Button
              variant="ghost"
              onClick={() => hubSwitchDevice(filtered.id)}
            >
              {t("hub.nav.switchDevice")} · {filtered.name}
            </Button>
          ) : (
            <p className="sidebar-empty">{t("agents.first")}</p>
          ))}
      </PressStableList>
    );
  }
}

const AgentClearedRow = memo(function AgentClearedRow({
  t,
  locale,
  conversation,
  chatTitle,
  title,
  watchSummary,
  lastActivity,
  selected,
  onConversation,
  openMenu,
  onRestore,
}: {
  t: TFunction;
  locale: string;
  conversation: Conversation;
  chatTitle: string;
  title: string;
  watchSummary?: SessionWatchSummary;
  lastActivity: number;
  selected: boolean;
  onConversation: SidebarNavigation["onConversation"];
  openMenu: (anchor: MenuAnchor, target: MenuTarget) => void;
  onRestore: (id: string, agentId: string) => void;
}) {
  const label = title || t("chat.topic");
  const restoreLabel = t("agents.restoreConversation");
  const time = formatClearedTime(lastActivity, locale);
  const watchLabel = formatSessionWatchLabel(watchSummary, t);
  return (
    <li className="agent-activity-row">
      <button
        type="button"
        className={cn(
          "agent-activity-item agent-cleared-item",
          selected && "selected",
        )}
        data-session-id={conversation.id}
        data-cleared="true"
        data-watch={
          watchSummary
            ? watchSummary.hasActive
              ? "active"
              : "paused"
            : undefined
        }
        aria-current={selected ? "true" : undefined}
        aria-label={label}
        title={[
          label,
          conversation.kind === "topic" ? chatTitle : "",
          watchLabel,
          conversation.preview !== label ? conversation.preview : "",
        ]
          .filter(Boolean)
          .join("\n")}
        onClick={() => onConversation(conversation)}
        {...conversationIntent(
          conversation.chatId,
          conversation.kind === "topic" ? conversation.id : undefined,
        )}
        {...rowMenuHandlers((anchor) =>
          openMenu(anchor, {
            kind: "conversation",
            conversation,
            restorable: true,
          }),
        )}
      >
        <span className="truncate">{label}</span>
        {watchSummary && (
          <Radio
            className={cn(
              "agent-watch",
              !watchSummary.hasActive && "agent-watch-paused",
            )}
            role="img"
            aria-label={watchLabel}
          />
        )}
        {time && (
          <span className="agent-cleared-time tabular-nums" aria-hidden="true">
            {time}
          </span>
        )}
      </button>
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        className="agent-activity-action agent-cleared-restore text-muted-foreground"
        aria-label={restoreLabel}
        title={restoreLabel}
        onClick={() => onRestore(conversation.id, conversation.agentId)}
      >
        <RotateCcw aria-hidden="true" />
      </Button>
    </li>
  );
});

const AgentDraftRow = memo(function AgentDraftRow({
  t,
  draftKey,
  agentId,
  chatId,
  title,
  selected,
  onOpenChat,
  onNewChat,
  openMenu,
}: {
  t: TFunction;
  draftKey: string;
  agentId: string;
  chatId?: string;
  title: string;
  selected: boolean;
  onOpenChat: SidebarNavigation["onOpenChat"];
  onNewChat: SidebarNavigation["onNewChat"];
  openMenu: (anchor: MenuAnchor, target: MenuTarget) => void;
}) {
  const draftSummary = useComposerDraftSummary(draftKey);
  const draftPreview = formatDraftPreview(draftSummary, t);
  const draftTitle = draftPreview
    ? t("agents.draftPreview", { preview: draftPreview })
    : t("agents.draft");
  return (
    <li className="agent-activity-row">
      <button
        type="button"
        className={cn("agent-activity-item", selected && "selected")}
        data-draft="true"
        data-draft-key={draftKey}
        aria-current={selected ? "true" : undefined}
        aria-label={
          chatId ? title : t("agents.draftPreview", { preview: title })
        }
        title={[title, draftTitle].filter(Boolean).join("\n")}
        onClick={() => (chatId ? onOpenChat(chatId) : onNewChat(agentId))}
        {...rowMenuHandlers((anchor) =>
          openMenu(anchor, {
            kind: "draft",
            agentId,
            chatId,
            draftKey,
            title,
          }),
        )}
      >
        <span className="truncate">{title}</span>
        <PencilLine
          className="agent-draft"
          role="img"
          aria-label={t("agents.draft")}
        />
      </button>
    </li>
  );
});

const AgentActivityRow = memo(function AgentActivityRow({
  t,
  conversation,
  chatTitle,
  title,
  unread,
  draftKey,
  hasDraft,
  watchSummary,
  runStatus,
  pending,
  pinned,
  canClear,
  autoClearNotice,
  selected,
  onConversation,
  openMenu,
  onAction,
}: {
  t: TFunction;
  conversation: Conversation;
  chatTitle: string;
  title: string;
  unread: boolean;
  draftKey: string;
  hasDraft: boolean;
  watchSummary?: SessionWatchSummary;
  runStatus?: string;
  pending: boolean;
  pinned: boolean;
  canClear: boolean;
  autoClearNotice?: string;
  selected: boolean;
  onConversation: SidebarNavigation["onConversation"];
  openMenu: (anchor: MenuAnchor, target: MenuTarget) => void;
  onAction: (
    conversation: Conversation,
    pinned: boolean,
    trigger: HTMLButtonElement,
  ) => void;
}) {
  const draftSummary = useComposerDraftSummary(hasDraft ? draftKey : undefined);
  const draftPreview = hasDraft ? formatDraftPreview(draftSummary, t) : "";
  const draftTitle = hasDraft
    ? draftPreview
      ? t("agents.draftPreview", { preview: draftPreview })
      : t("agents.draft")
    : "";
  const watchLabel = formatSessionWatchLabel(watchSummary, t);
  const working = !!runStatus && isWorking(runStatus);
  const waiting = runStatus === "waiting";
  const waitingBlocked = runStatus === "waiting_blocked";
  const StatusIcon =
    pending || runStatus === "waiting_user"
      ? CirclePause
      : waitingBlocked
        ? CircleAlert
        : waiting
          ? Clock
          : runStatus === "unknown"
            ? CircleHelp
            : working
              ? LoaderCircle
              : undefined;
  const label = title || t("chat.topic");
  const status = pending
    ? t("agents.pending")
    : waitingBlocked
      ? t("after.statusBlocked")
      : waiting
        ? t("after.statusWaiting")
        : runStatus
          ? t(`status.${runStatus}`)
          : "";
  const actionLabel = pinned
    ? t("agents.unpinConversation")
    : t("agents.clearActivity", { title: label });
  const showAutoClearNotice =
    Boolean(autoClearNotice) &&
    !hasDraft &&
    !watchSummary?.hasActive &&
    !StatusIcon &&
    !unread &&
    !pinned;
  return (
    <li className="agent-activity-row">
      <button
        type="button"
        className={cn("agent-activity-item", selected && "selected")}
        data-session-id={conversation.id}
        data-draft={hasDraft ? "true" : undefined}
        data-draft-key={draftKey}
        data-watch={
          watchSummary
            ? watchSummary.hasActive
              ? "active"
              : "paused"
            : undefined
        }
        data-auto-clear-warning={showAutoClearNotice ? "true" : undefined}
        aria-current={selected ? "true" : undefined}
        aria-label={label}
        {...conversationIntent(
          conversation.chatId,
          conversation.kind === "topic" ? conversation.id : undefined,
        )}
        title={[
          label,
          conversation.kind === "topic" ? chatTitle : "",
          watchLabel,
          draftTitle,
          status,
          unread ? t("agents.unread") : "",
          showAutoClearNotice ? autoClearNotice : "",
        ]
          .filter(Boolean)
          .join("\n")}
        onClick={() => onConversation(conversation)}
        {...rowMenuHandlers((anchor) =>
          openMenu(anchor, {
            kind: "conversation",
            conversation,
            clearable: canClear,
            draftKey: hasDraft ? draftKey : undefined,
          }),
        )}
      >
        <span className="truncate">{label}</span>
        {watchSummary && (
          <Radio
            className={cn(
              "agent-watch",
              !watchSummary.hasActive && "agent-watch-paused",
            )}
            role="img"
            aria-label={watchLabel}
          />
        )}
        {showAutoClearNotice && (
          <Hourglass
            className="agent-auto-clear-notice"
            role="img"
            aria-label={autoClearNotice}
          />
        )}
        {hasDraft && (
          <PencilLine
            className="agent-draft"
            role="img"
            aria-label={t("agents.draft")}
          />
        )}
        {StatusIcon && (
          <StatusIcon
            className={cn(
              "agent-working",
              waitingBlocked && "agent-working-blocked",
              StatusIcon === LoaderCircle &&
                "animate-spin motion-reduce:animate-none",
            )}
            role="img"
            aria-label={status}
          />
        )}
        {unread && (
          <span
            className="agent-unread"
            role="img"
            aria-label={t("agents.unread")}
          />
        )}
      </button>
      {(pinned || canClear) && (
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          className={cn(
            "agent-activity-action",
            pinned ? "agent-activity-pin" : "agent-activity-clear",
          )}
          aria-label={actionLabel}
          title={actionLabel}
          onClick={(event) =>
            onAction(conversation, pinned, event.currentTarget)
          }
        >
          {pinned ? <Pin className="fill-current" /> : <EraserFillIcon />}
        </Button>
      )}
    </li>
  );
});

const stopPropagation = {
  onPointerDown: (event: React.SyntheticEvent) => event.stopPropagation(),
  onMouseDown: (event: React.SyntheticEvent) => event.stopPropagation(),
  onTouchStart: (event: React.SyntheticEvent) => event.stopPropagation(),
  onKeyDown: (event: React.SyntheticEvent) => event.stopPropagation(),
  onClick: (event: React.SyntheticEvent) => event.stopPropagation(),
};

const AgentRow = memo(function AgentRow({
  row,
  expansion,
  layout,
  selected,
  open: controlledOpen,
  onOpenChange: controlledOpenChange,
  clearedOnly,
  unread,
  waiting,
  working,
  draftCount,
  watchCount,
  defaultExpanded,
  children,
  onChoose,
  onPreview,
  onProfile,
  onChat,
  onTerminal,
  onClear,
  onMenu,
  onPendingClick,
}: {
  row: DirectoryRow;
  expansion?: Map<string, boolean>;
  layout: AgentSidebarLayout;
  selected: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  clearedOnly?: boolean;
  unread: boolean;
  waiting: number;
  working: number;
  draftCount: number;
  watchCount: number;
  defaultExpanded: boolean;
  children: React.ReactNode;
  onChoose: () => void;
  onPreview?: () => void;
  onProfile?: () => void;
  onChat?: () => void;
  onTerminal?: () => void;
  onClear?: () => void;
  onMenu?: (anchor: MenuAnchor) => void;
  onPendingClick?: () => void;
}) {
  const { t } = useTranslation();
  const { agent, node, snapshot, key } = row;
  const name = node ? agent.name + " · " + node.name : agent.name;
  const workingLabel = t("agents.workingCount", { count: working });
  const draftCountLabel = t("agents.draftCount", { count: draftCount });
  const watchCountLabel = t("agents.watchCount", { count: watchCount });
  const pendingLabel = `${t("agents.pending")} ${waiting}`;
  const clearLabel = t("agents.clearAgentReadActivity", { name });
  const chatLabel = t("agents.openChat", { name });
  const terminalLabel = t("agents.openTerminal", { name });
  const moreLabel = t("agents.moreActions", { name });
  const [localOpen, setLocalOpen] = useState(
    () => expansion?.get(key) ?? defaultExpanded,
  );
  const [trackedDefault, setTrackedDefault] = useState(defaultExpanded);
  if (trackedDefault !== defaultExpanded) {
    setTrackedDefault(defaultExpanded);
    setLocalOpen(defaultExpanded);
  }
  useEffect(() => {
    if (expansion) expansion.set(key, localOpen);
  }, [expansion, key, localOpen]);
  const open = controlledOpen ?? localOpen;
  const onOpenChange = controlledOpenChange ?? setLocalOpen;
  const hasCollapsedStatus =
    (!!snapshot || !(open && children)) &&
    (watchCount > 0 || draftCount > 0 || waiting > 0 || working > 0 || unread);
  const {
    attributes,
    listeners,
    setNodeRef,
    setActivatorNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({ id: key });

  const statusNode = (
    <span className="agent-contact-status">
      {watchCount > 0 && (
        <span
          className="agent-watch-count"
          role="img"
          aria-label={watchCountLabel}
          title={watchCountLabel}
        >
          <Radio className="agent-watch" aria-hidden="true" />
          {watchCount > 1 && <span>{watchCount}</span>}
        </span>
      )}
      {draftCount > 0 && (
        <span
          className="agent-draft-count"
          role="img"
          aria-label={draftCountLabel}
          title={draftCountLabel}
        >
          <PencilLine className="agent-draft" aria-hidden="true" />
          {draftCount > 1 && <span>{draftCount}</span>}
        </span>
      )}
      {waiting > 0 &&
        (onPendingClick ? (
          <button
            type="button"
            className="pending-mark"
            aria-label={pendingLabel}
            title={pendingLabel}
            {...stopPropagation}
            onClick={(event) => {
              event.stopPropagation();
              onPendingClick();
            }}
          >
            <CirclePause aria-hidden="true" />
            <span>{waiting}</span>
          </button>
        ) : (
          <span
            className="pending-mark"
            role="img"
            aria-label={pendingLabel}
            title={pendingLabel}
          >
            <CirclePause aria-hidden="true" />
            <span>{waiting}</span>
          </span>
        ))}
      {working > 0 && (
        <span
          className="agent-working-count"
          role="img"
          aria-label={workingLabel}
          title={workingLabel}
        >
          <span className="agent-working-bars" aria-hidden="true">
            <span />
            <span />
            <span />
          </span>
          <span>{working}</span>
        </span>
      )}
      {unread && (
        <span
          className="agent-unread"
          role="img"
          aria-label={t("agents.unread")}
          title={t("agents.unread")}
        />
      )}
    </span>
  );

  const toggleSlot = (
    <span className="agent-activity-toggle-slot">
      {children ? (
        <CollapsibleTrigger asChild>
          <Button
            variant="ghost"
            size="icon-xs"
            className="agent-activity-toggle"
            aria-label={t("agents.toggleActivity", {
              name,
            })}
            title={t("agents.toggleActivity", { name })}
            {...stopPropagation}
          >
            <ChevronDown />
          </Button>
        </CollapsibleTrigger>
      ) : (
        <span className="agent-activity-toggle-empty" aria-hidden="true">
          <ChevronDown />
        </span>
      )}
    </span>
  );

  const selectButton = (
    <button
      className="agent-select"
      data-menu-focus
      ref={setActivatorNodeRef}
      {...attributes}
      aria-label={name}
      title={name}
      aria-current={selected ? "true" : undefined}
      onFocus={onPreview}
    >
      <span className="contact-name">
        <span className="truncate">{agent.name}</span>
        {node && (
          <span className="inline-flex max-w-[55%] shrink-0 items-center gap-1 text-[11px] font-normal text-muted-foreground">
            <Laptop className="size-3 shrink-0" aria-hidden="true" />
            <span className="truncate">{node.name}</span>
            {!node.online ? (
              <span>{t("hub.device.status.offline")}</span>
            ) : (
              node.draining && <span>{t("hub.device.status.draining")}</span>
            )}
          </span>
        )}
      </span>
    </button>
  );

  return (
    <Collapsible
      open={open}
      onOpenChange={onOpenChange}
      ref={setNodeRef}
      className={cn("agent-group", isDragging && "dragging")}
      data-agent-id={snapshot ? undefined : agent.id}
      data-device-key={key}
      data-layout={layout}
      data-sortable="true"
      style={{
        transform: CSS.Translate.toString(transform && { ...transform, x: 0 }),
        transition,
      }}
    >
      <div
        className={cn("agent-contact", selected && "selected")}
        data-layout={layout}
        data-has-status={hasCollapsedStatus ? "true" : undefined}
        data-remote={node ? "" : undefined}
        {...listeners}
        {...(onMenu && rowMenuHandlers(onMenu))}
        onPointerDown={(event) => {
          listeners?.onPointerDown?.(event);
          if (!isDragging && event.button === 0) onPreview?.();
        }}
        onClick={() => {
          if (isDragging) return;
          onChoose();
          if (children && !snapshot && (!expansion || selected))
            onOpenChange(!open);
        }}
        onPointerEnter={() => {
          if (!isDragging) onPreview?.();
        }}
      >
        {snapshot ? (
          <AgentAvatar agent={agent} nodeId={node?.nodeId} local={!node} />
        ) : (
          <Button
            variant="ghost"
            className="agent-profile-trigger size-auto rounded-full border-0 p-0"
            aria-label={t("agents.openProfile", { name })}
            title={t("agents.openProfile", { name })}
            {...stopPropagation}
            onClick={(event) => {
              event.stopPropagation();
              onProfile?.();
            }}
          >
            <AgentAvatar agent={agent} />
          </Button>
        )}
        {layout === "single" ? (
          <div className="agent-contact-content">
            {selectButton}
            <div className="agent-contact-tail">
              {statusNode}
              <div className="agent-quick-actions" {...stopPropagation}>
                {onClear && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    className="agent-clear-steady"
                    aria-label={clearLabel}
                    title={clearLabel}
                    onClick={onClear}
                  >
                    <EraserFillIcon />
                  </Button>
                )}
                {onChat && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    aria-label={chatLabel}
                    title={chatLabel}
                    onClick={onChat}
                  >
                    <MessageCircleFillIcon />
                  </Button>
                )}
              </div>
              {toggleSlot}
            </div>
          </div>
        ) : (
          <div className="agent-contact-content">
            <div className="agent-contact-header">
              {selectButton}
              {statusNode}
              {toggleSlot}
            </div>
            <div className="agent-action-strip" {...stopPropagation}>
              {onChat && (
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  className="agent-strip-btn"
                  aria-label={chatLabel}
                  title={chatLabel}
                  onClick={onChat}
                >
                  <MessageCircleFillIcon />
                  <span className="agent-strip-label">{t("agents.chat")}</span>
                </Button>
              )}
              {onTerminal && (
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  className="agent-strip-btn"
                  aria-label={terminalLabel}
                  title={terminalLabel}
                  onClick={onTerminal}
                >
                  <TerminalFillIcon />
                  <span className="agent-strip-label">
                    {t("workspace.terminal")}
                  </span>
                </Button>
              )}
              {onClear && (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  className="agent-strip-btn agent-strip-icon agent-clear-steady"
                  aria-label={clearLabel}
                  title={clearLabel}
                  onClick={onClear}
                >
                  <EraserFillIcon />
                </Button>
              )}
              {onMenu && (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  className="agent-strip-btn agent-strip-icon agent-strip-more"
                  aria-label={moreLabel}
                  title={moreLabel}
                  onClick={(event) => {
                    const rect = event.currentTarget.getBoundingClientRect();
                    onMenu({
                      x: rect.left,
                      y: rect.bottom + 4,
                      trigger: event.currentTarget,
                    });
                  }}
                >
                  <Ellipsis aria-hidden="true" />
                </Button>
              )}
            </div>
          </div>
        )}
      </div>
      {!!children && (
        <CollapsibleContent>
          <ul
            className={cn(
              "agent-activity-list",
              clearedOnly && "cleared-only-rail",
            )}
          >
            {children}
          </ul>
        </CollapsibleContent>
      )}
    </Collapsible>
  );
});

// Snapshot IDs are only meaningful on their original device. Never prefetch,
// clear or open a context menu against the currently mounted API for these rows.
const SnapshotAgent = memo(function SnapshotAgent({
  row,
  onOpenDevice,
  onPendingClick,
  topicSort,
  ...props
}: {
  row: DirectoryRow;
  layout: AgentSidebarLayout;
  expansion?: Map<string, boolean>;
  defaultExpanded: boolean;
  selected: boolean;
  onOpenDevice: OpenDevice;
  onPendingClick?: () => void;
  topicSort: AgentTopicSort;
}) {
  const { t } = useTranslation();
  const { agent, node, snapshot } = row;
  if (!snapshot) return null;
  const open = (target: Omit<RemoteOpenTarget, "agentId"> = {}) =>
    onOpenDevice(node, { agentId: agent.id, ...target });
  const chats = new Map(snapshot.chats.map((chat) => [chat.id, chat]));
  const sessions = snapshot.conversations;
  const entries = sessions.flatMap((item) => {
    const chat = chats.get(item.chatId);
    if (
      !chat ||
      item.backgroundOnly ||
      isConversationCleared(item, item.clearedSequence)
    )
      return [];
    const topic = item.kind === "topic";
    return [
      {
        id: item.id,
        chatId: item.chatId,
        topicId: topic ? item.id : undefined,
        label: topic
          ? item.title || t("chat.topic")
          : displayChatTitle(chat, t),
        unread: item.unreadSequence > (item.readSequence ?? 0),
        ...sidebarConversationTimestamps(item, chat),
      },
    ];
  });
  // A Chat with topic activity already has its own entries. Avoid adding
  // a second, empty parent row that disappears when the workspace mounts.
  const represented = new Set(sessions.map((item) => item.chatId));
  for (const chat of chats.values()) {
    if (!represented.has(chat.id))
      entries.push({
        id: chat.id,
        chatId: chat.id,
        topicId: undefined,
        label: displayChatTitle(chat, t),
        unread: false,
        createdAt: chat.createdAt,
        activityAt: chat.updatedAt,
      });
  }
  entries.sort((a, b) => compareSidebarEntries(a, b, topicSort, 0));
  return (
    <AgentRow
      {...props}
      row={row}
      onPendingClick={onPendingClick}
      onChoose={() => open()}
      onChat={
        !node || (node.online && !node.draining)
          ? () => open({ newChat: true })
          : undefined
      }
      unread={entries.some((entry) => entry.unread)}
      waiting={snapshot.waiting}
      working={snapshot.working}
      draftCount={0}
      watchCount={0}
    >
      {entries.length > 0 &&
        entries.map(({ id, chatId, topicId, label, unread }) => (
          <li key={id} className="agent-activity-row">
            <button
              type="button"
              className="agent-activity-item"
              title={label}
              onClick={() => open({ chatId, topicId })}
            >
              <span className="truncate">{label}</span>
              {unread && (
                <span
                  className="agent-unread"
                  role="img"
                  aria-label={t("agents.unread")}
                />
              )}
            </button>
          </li>
        ))}
    </AgentRow>
  );
});
