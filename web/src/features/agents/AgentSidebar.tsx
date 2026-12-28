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
  Eye,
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
import { toast } from "sonner";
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
import type { Agent, Chat as ChatRecord, Conversation } from "@/api/types.gen";
import {
  classifySessionSource,
  preferredMainChat,
  type ChatSourceBadge,
  type MasterChatStatus,
} from "@/components/workbench/chatHistoryModel";
import { chatSourceBadgeLabel } from "@/components/workbench/ChatSourceIcon";
import { AgentBackgroundRing, AgentWorkingBars } from "./AgentWorkingBars";
import type {
  AttentionDomainCounts,
  AttentionItem,
} from "@/features/inbox/attentionModel";
import type { MasterSideOpenTarget } from "@/features/inbox/MasterTasksPad";
import { MasterSidebarCard } from "./MasterSidebarCard";
import {
  HostProvider,
  LOCAL_HOST_ID,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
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
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { partitionSidebarAgents } from "@/features/nodes/hostScopeLogic";
import { HostIcon, HostScopeMenuItems } from "@/features/nodes/HostScopeMenu";
import {
  hostDisplayName,
  type HostScopeController,
} from "@/features/nodes/useHostScope";
import {
  rowMenuHandlers,
  type MenuAnchor,
} from "@/components/ui/action-context-menu";
import {
  clearComposerDraft,
  conversationDraftKey,
  formatDraftPreview,
  hasConversationDraft,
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
import { isConversationUnread } from "./useConversationReadState";
import {
  EraserFillIcon,
  MessageCircleFillIcon,
  TerminalFillIcon,
} from "./sidebarIcons";
import { pinId, type MultiHostRecentState } from "./useRecentState";
import type {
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
const emptyStringSet: ReadonlySet<string> = new Set();
const emptyReadCursors: Record<string, number> = {};
const emptyAttentionItems: AttentionItem[] = [];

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

function AgentMainCue({
  status,
  hasDraft,
  watchSummary,
}: {
  status?: MasterChatStatus;
  hasDraft?: boolean;
  watchSummary?: SessionWatchSummary;
}) {
  const { t } = useTranslation();
  if (!status && !hasDraft && !watchSummary) return null;
  const watchLabel = formatSessionWatchLabel(watchSummary, t);
  let statusNode: ReactNode = null;
  switch (status) {
    case "running":
      statusNode = (
        <span
          className="sidebar-secretary-main-cue"
          role="status"
          aria-label={t("agents.working")}
          title={t("agents.working")}
        >
          <AgentWorkingBars />
        </span>
      );
      break;
    case "background":
    case "background_quiet": {
      const quiet = status === "background_quiet";
      const label = t(
        quiet
          ? "chat.backgroundTasks.sidebarQuiet"
          : "chat.backgroundTasks.sidebarWaiting",
      );
      statusNode = (
        <span
          className="sidebar-secretary-main-cue"
          role="status"
          aria-label={label}
          title={label}
        >
          <AgentBackgroundRing quiet={quiet} />
        </span>
      );
      break;
    }
    case "waiting_user":
      statusNode = (
        <CirclePause
          className="sidebar-secretary-main-icon is-attention"
          role="status"
          aria-label={t("status.waiting_user")}
        />
      );
      break;
    case "waiting_blocked":
      statusNode = (
        <CircleAlert
          className="sidebar-secretary-main-icon is-attention"
          role="status"
          aria-label={t("after.statusBlocked")}
        />
      );
      break;
    case "unknown":
      statusNode = (
        <CircleHelp
          className="sidebar-secretary-main-icon is-attention"
          role="status"
          aria-label={t("status.unknown")}
        />
      );
      break;
    case "waiting":
    case "queued":
    case "paused":
      statusNode = (
        <Clock
          className="sidebar-secretary-main-icon"
          role="status"
          aria-label={t(
            status === "waiting"
              ? "after.statusWaiting"
              : status === "queued"
                ? "status.queued"
                : "status.paused",
          )}
        />
      );
      break;
    case "unread":
      statusNode = (
        <span
          className="agent-unread"
          role="status"
          aria-label={t("agents.unread")}
          title={t("agents.unread")}
        />
      );
      break;
  }
  return (
    <>
      {statusNode}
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
      {hasDraft && (
        <PencilLine
          className="agent-draft"
          role="img"
          aria-label={t("agents.draft")}
        />
      )}
    </>
  );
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

const sidebarMouseSensorOptions = { activationConstraint: { distance: { y: 10 } } };
const sidebarTouchSensorOptions = {
  activationConstraint: { delay: 200, tolerance: 5 },
};
const sidebarKeyboardSensorOptions = {
  coordinateGetter: sortableKeyboardCoordinates,
};

export const AgentSidebar = memo(function AgentSidebar({
  overviewsByHost,
  activitiesByHost,
  hostScope,
  connectionControl,
  ordering: {
    rows,
    sort,
    setSort,
    filter,
    setFilter,
    pinnedSet,
    togglePinAgent,
    hiddenSet,
    hideAgent,
    unhideAgent,
    unhideAgents,
    pinnedOnly,
    setPinnedOnly,
    groupByDevice,
    setGroupByDevice,
    collapsedDevices,
    toggleDeviceCollapsed,
    moveAgent,
  },
  recent,
  draftKeysByHost,
  draftActivityByHost,
  selected,
  selectedHostId,
  readCursorsByHost,
  protectedAttentionSessionsByHost,
  selectedSessionId,
  selectedDraftKey,
  visible,
  autoClearWarningsByHost,
  sessionWatchesByHost,
  revealClearedRequest,
  onInteractingChange,
  markRead,
  markUnread,
  onSearch,
  onCreate,
  onChoose,
  onPreview,
  attentionCount = 0,
  attentionOpen = false,
  secretaryEntry,
  masterMainStatus,
  masterChatId,
  attentionItems,
  activeSideSessionId,
  onOpenAttention,
  onPreviewAttention,
  onOpenMasterSideItem,
  ...navigation
}: SidebarNavigation & {
  overviewsByHost: ReadonlyMap<HostId, WorkbenchOverview>;
  activitiesByHost: ReadonlyMap<HostId, WorkbenchOverview>;
  hostScope: HostScopeController;
  connectionControl?: ReactNode;
  ordering: ReturnType<typeof useAgentOrder>;
  recent: MultiHostRecentState;
  draftKeysByHost: ReadonlyMap<HostId, ReadonlySet<string>>;
  draftActivityByHost: ReadonlyMap<HostId, ReadonlyMap<string, number>>;
  selected: string;
  selectedHostId: HostId;
  readCursorsByHost: ReadonlyMap<HostId, Record<string, number>>;
  protectedAttentionSessionsByHost?: ReadonlyMap<HostId, ReadonlySet<string>>;
  selectedSessionId?: string;
  selectedDraftKey?: string;
  visible: boolean;
  autoClearWarningsByHost?: ReadonlyMap<
    HostId,
    ReadonlyMap<string, AutoClearEvaluation>
  >;
  sessionWatchesByHost?: ReadonlyMap<
    HostId,
    ReadonlyMap<string, SessionWatchSummary>
  >;
  revealClearedRequest?: {
    nonce: number;
    agentKeys: string[];
  };
  onInteractingChange?: (interacting: boolean) => void;
  markRead: (
    hostId: HostId,
    items: Pick<Conversation, "id" | "unreadSequence" | "manualUnreadSequence">[],
  ) => void;
  markUnread?: (hostId: HostId, items: Conversation[]) => void;
  onSearch: MouseEventHandler<HTMLButtonElement>;
  onCreate?: () => void;
  onChoose: (agentKey: string) => void;
  onPreview: (agentKey: string) => void;
  attentionCount?: number;
  attentionOpen?: boolean;
  masterMainStatus?: MasterChatStatus;
  masterChatId?: string;
  attentionItems?: AttentionItem[];
  activeSideSessionId?: string;
  secretaryEntry?: {
    hostId: HostId;
    agent: Agent;
    key: string;
    domainCounts: AttentionDomainCounts;
  };
  onOpenAttention?: (target?: { hostId?: HostId; agentId?: string }) => void;
  onPreviewAttention?: () => void;
  onOpenMasterSideItem?: (target: MasterSideOpenTarget) => void;
}) {
  const { t, i18n } = useTranslation();
  const registry = useHostRegistry();
  const { onShared, onOpen, onOpenChat, onNewChat } = navigation;
  const secretaryHost = secretaryEntry && registry.getHost(secretaryEntry.hostId);
  const onConversation = useEventCallback(navigation.onConversation);
  const stableOnOpen = useEventCallback(onOpen);
  const stableOnOpenChat = useEventCallback(onOpenChat);
  const stableOnNewChat = useEventCallback(onNewChat);
  const stableOnChoose = useEventCallback(onChoose);
  const stableOnPreview = useEventCallback(onPreview);
  const stableOnOpenAttention = useEventCallback(
    (target?: { hostId?: HostId; agentId?: string }) =>
      onOpenAttention?.(target),
  );
  const handleOpenMasterAttention = useCallback(
    () => stableOnOpenAttention(),
    [stableOnOpenAttention],
  );
  const secretaryKey = secretaryEntry?.key;
  const secretaryCanProfile = Boolean(secretaryHost?.capabilities.profile);
  const handleOpenMasterProfile = useMemo(
    () =>
      secretaryCanProfile && secretaryKey
        ? () => stableOnOpen(toolTab("profile"), secretaryKey)
        : undefined,
    [secretaryCanProfile, secretaryKey, stableOnOpen],
  );
  const handleLensOpenChange = useCallback(
    (agentKey: string, expanded: boolean) => {
      setLensCollapsed((current) =>
        current[agentKey] === !expanded
          ? current
          : { ...current, [agentKey]: !expanded },
      );
    },
    [],
  );
  const handleMuteCleared = useCallback((agentKey: string, muted: boolean) => {
    const expanded = !muted;
    setExpandedCleared((current) =>
      Boolean(current[agentKey]) === expanded
        ? current
        : { ...current, [agentKey]: expanded },
    );
  }, []);
  const handleShowMoreCleared = useCallback((agentKey: string, nextLimit: number) => {
    setClearedLimits((current) => ({ ...current, [agentKey]: nextLimit }));
  }, []);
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
  const [showCleared, setShowCleared] = useState(false);
  const [hiddenSectionOpen, setHiddenSectionOpen] = useState(false);
  const [clearedLimits, setClearedLimits] = useState<Record<string, number>>(
    {},
  );
  const [expandedCleared, setExpandedCleared] = useState<
    Record<string, boolean>
  >({});
  const [lensCollapsed, setLensCollapsed] = useState<Record<string, boolean>>(
    {},
  );
  const [pointerInside, setPointerInside] = useState(false);
  const [focusInside, setFocusInside] = useState(false);
  const lastRevealClearedRef = useRef(revealClearedRequest?.nonce ?? 0);
  const sidebarRef = useRef<HTMLDivElement>(null);
  const allPanelRef = useRef<HTMLDivElement>(null);
  const clearedToggleRef = useRef<HTMLButtonElement>(null);
  const pendingScrollAnchorRef = useRef<{
    agentKey: string;
    offset: number | null;
    revealGroup: boolean;
  } | null>(null);

  const hasDevices = hostScope.hasMultipleHosts;
  const filteredHost = hostScope.singleActiveHost;
  const showLocalShared =
    registry.localHost !== null && hostScope.isIncluded(LOCAL_HOST_ID);

  const directoryRows = useMemo(
    () =>
      secretaryEntry
        ? rows.filter((row) => row.key !== secretaryEntry.key)
        : rows,
    [rows, secretaryEntry],
  );

  const { visibleRows, hiddenRows, pinnedCount } = useMemo(
    () =>
      partitionSidebarAgents(directoryRows, {
        includedHostIds: hostScope.activeHostIds,
        hiddenKeys: hiddenSet,
        pinnedKeys: pinnedSet,
        pinnedOnly,
      }),
    [directoryRows, hostScope.activeHostIds, hiddenSet, pinnedSet, pinnedOnly],
  );

  const handleHideAgent = useEventCallback((agentKey: string, name: string) => {
    hideAgent(agentKey);
    toast(t("agents.hiddenToast", { name }), {
      action: {
        label: t("agents.autoClearUndo"),
        onClick: () => unhideAgent(agentKey),
      },
    });
  });

  const activeFilterChipLabel = hostScope.isFiltered
    ? hostScope.singleActiveHost
      ? hostDisplayName(hostScope.singleActiveHost, t)
      : hostScope.activeHosts.length === 0
        ? t("hub.devices.noneSelected")
        : t("hub.devices.selectedCount", {
            selected: hostScope.activeHosts.length,
            total: hostScope.hosts.length,
          })
    : undefined;

  const sidebarItems = useMemo(() => {
    const rowsByHost = new Map<HostId, DirectoryRow[]>();
    for (const row of visibleRows) {
      const list = rowsByHost.get(row.hostId);
      if (list) list.push(row);
      else rowsByHost.set(row.hostId, [row]);
    }

    type ConversationItem = {
      hostId: HostId;
      conversation: Conversation;
      agent: DirectoryRow["agent"];
      chat: WorkbenchOverview["chats"][number];
      sourceBadge: ChatSourceBadge;
      title: string;
      unread: boolean;
      run: WorkbenchOverview["runs"][number] | undefined;
      pending: boolean;
      hasProtectedAttention: boolean;
      draftKey: string;
      hasDraft: boolean;
      watchSummary: SessionWatchSummary | undefined;
      hasActiveWatch: boolean;
      pinIndex: number | undefined;
      readAndIdle: boolean;
      canClear: boolean;
      canClearAfterRead: boolean;
    };
    type ClearedItem = ConversationItem & { lastActivity: number };
    type SidebarChildEntry =
      | {
          kind: "conversation";
          item: ConversationItem;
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
    type AgentSidebarModel = {
      row: DirectoryRow;
      chats: WorkbenchOverview["chats"];
      mainConversation?: Conversation;
      mainStatus?: MasterChatStatus;
      mainUnread: boolean;
      mainDraftKey?: string;
      mainHasDraft: boolean;
      mainWatch?: SessionWatchSummary;
      conversations: ConversationItem[];
      entries: SidebarChildEntry[];
      draftCount: number;
      watchCount: number;
      cleared: ClearedItem[];
      clearable: Conversation[];
      unread: boolean;
      waiting: number;
      working: number;
    };

    const byKey = new Map<string, AgentSidebarModel>();
    let totalCleared = 0;

    for (const [hostId, hostRows] of rowsByHost) {
      const activity = activitiesByHost.get(hostId);
      const readCursors = readCursorsByHost.get(hostId) ?? emptyReadCursors;
      const hostRecent = recent.forHost(hostId);
      const draftKeys = draftKeysByHost.get(hostId) ?? emptyStringSet;
      const draftActivity = draftActivityByHost.get(hostId);

      const agentsById = new Map(hostRows.map((row) => [row.agent.id, row.agent]));
      const chats = activity?.chats ?? [];
      const runs = activity?.runs ?? [];
      const conversations = activity?.conversations ?? [];
      const requests = activity?.requests ?? [];

      const chatsById = new Map(chats.map((chat) => [chat.id, chat]));
      const chatsByAgent = groupBy(chats, (chat) => chat.agentId);
      const runsByAgent = groupBy(runs, (run) => run.agentId);
      const runsBySession = groupBy(runs, (run) => run.sessionId);
      const activityByAgent = groupBy(conversations, (item) => item.agentId);
      const pendingSessions = new Set(requests.map((req) => req.sessionId));
      const protectedAttention =
        protectedAttentionSessionsByHost?.get(hostId) ?? emptyStringSet;
      const pinOrder = new Map(
        hostRecent.pins.map((pin, index) => [pinId(pin), index]),
      );
      const unpinnedIndex = hostRecent.pins.length;
      const mainChats = new Set<string>();
      const canonicalMainChatByAgent = new Map<
        string,
        WorkbenchOverview["chats"][number]
      >();
      const canonicalMainSessionByAgent = new Map<string, Conversation>();
      const canonicalMainSessionIds = new Set<string>();

      for (const row of hostRows) {
        const agentChats = chatsByAgent.get(row.agent.id) ?? [];
        const agentActivity = activityByAgent.get(row.agent.id) ?? [];
        const canonical = preferredMainChat(
          { chats: agentChats, conversations: agentActivity },
          row.agent.id,
        );
        if (canonical) {
          canonicalMainChatByAgent.set(row.agent.id, canonical);
          const mainConv = agentActivity.find(
            (item) => item.chatId === canonical.id && item.kind === "main",
          );
          if (mainConv) {
            canonicalMainSessionByAgent.set(row.agent.id, mainConv);
            canonicalMainSessionIds.add(mainConv.id);
          }
        }
      }

      const conversationItems: ConversationItem[] = conversations.flatMap(
        (conversation) => {
          const agent = agentsById.get(conversation.agentId);
          const chat = chatsById.get(conversation.chatId);
          if (!agent || agent.archived || !chat) return [];
          if (conversation.kind === "main") mainChats.add(conversation.chatId);
          // Each Agent's canonical main Chat is bound directly to the Agent row
          // rather than listed in the child Topics list.
          if (canonicalMainSessionIds.has(conversation.id)) return [];
          const { badge: sourceBadge } = classifySessionSource(
            conversation,
            chat,
          );
          const title =
            conversation.kind === "main"
              ? displayChatTitle(chat, t)
              : conversation.title || t("chat.topic");
          const unread = isConversationUnread(
            conversation,
            readCursors[conversation.id] ?? 0,
          );
          const sessionRuns = runsBySession.get(conversation.id);
          const run =
            sessionRuns?.find(
              (run) => run.status !== "queued" && run.status !== "paused",
            ) ?? sessionRuns?.find((run) => run.waiting);
          const pending = pendingSessions.has(conversation.id);
          const hasProtectedAttention = protectedAttention.has(conversation.id);
          const draftKey = draftKeys.has(conversation.id)
            ? conversation.id
            : conversationDraftKey(conversation);
          const hasDraft = hasConversationDraft(draftKeys, conversation);
          const pinIndex = pinOrder.get(conversation.id);
          const watchSummary = sessionWatchesByHost
            ?.get(hostId)
            ?.get(conversation.id);
          const hasActiveWatch = Boolean(watchSummary?.hasActive);
          const idleForClear =
            !run &&
            !pending &&
            !hasProtectedAttention &&
            !hasDraft &&
            !hasActiveWatch;
          const readAndIdle = !unread && idleForClear;
          return [
            {
              hostId,
              conversation,
              agent,
              chat,
              sourceBadge,
              title,
              unread,
              run,
              pending,
              hasProtectedAttention,
              draftKey,
              hasDraft,
              watchSummary,
              hasActiveWatch,
              pinIndex,
              readAndIdle,
              canClear: readAndIdle && pinIndex === undefined,
              canClearAfterRead: idleForClear && pinIndex === undefined,
            },
          ];
        },
      );

      const activityItems = conversationItems.filter(
        ({
          conversation,
          unread,
          run,
          pending,
          hasProtectedAttention,
          hasDraft,
          hasActiveWatch,
          pinIndex,
        }) => {
          const effectiveCleared = Object.hasOwn(
            hostRecent.cleared,
            conversation.id,
          )
            ? hostRecent.cleared[conversation.id]
            : (conversation.clearedSequence ?? 0);
          return (
            pinIndex !== undefined ||
            unread ||
            run ||
            pending ||
            hasProtectedAttention ||
            hasDraft ||
            hasActiveWatch ||
            hasUnclearedActivity(conversation, effectiveCleared)
          );
        },
      );
      const itemsByAgent = groupBy(activityItems, ({ agent }) => agent.id);

      const cleared: ClearedItem[] = conversationItems
        .filter(({ readAndIdle, pinIndex, conversation }) => {
          const effectiveCleared = Object.hasOwn(
            hostRecent.cleared,
            conversation.id,
          )
            ? hostRecent.cleared[conversation.id]
            : (conversation.clearedSequence ?? 0);
          return (
            readAndIdle &&
            pinIndex === undefined &&
            hasSidebarActivity(conversation) &&
            isConversationCleared(conversation, effectiveCleared)
          );
        })
        .map((item) => ({
          ...item,
          lastActivity: Math.max(
            Date.parse(item.conversation.messageAt || item.chat.updatedAt) || 0,
            Date.parse(item.conversation.finishedAt ?? "") || 0,
          ),
        }))
        .sort(
          (a, b) =>
            (b.conversation.clearedAt ?? 0) - (a.conversation.clearedAt ?? 0) ||
            b.lastActivity - a.lastActivity,
        );
      totalCleared += cleared.length;
      const clearedByAgent = groupBy(cleared, ({ agent }) => agent.id);

      for (const row of hostRows) {
        const { agent } = row;
        const agentChats = chatsByAgent.get(agent.id) ?? [];
        const agentRuns = runsByAgent.get(agent.id) ?? [];
        const agentActivity = activityByAgent.get(agent.id) ?? [];
        const agentConversations = itemsByAgent.get(agent.id) ?? [];
        const canonicalMainChat = canonicalMainChatByAgent.get(agent.id);
        const mainConversation = canonicalMainSessionByAgent.get(agent.id);
        const mainSessionId = mainConversation?.id;

        const mainRuns = mainSessionId
          ? (runsBySession.get(mainSessionId) ?? [])
          : [];
        const mainPending = mainSessionId
          ? pendingSessions.has(mainSessionId)
          : false;
        const mainUnread = mainConversation
          ? isConversationUnread(
              mainConversation,
              readCursors[mainConversation.id] ?? 0,
            )
          : false;
        let mainStatus: MasterChatStatus | undefined;
        if (
          mainPending ||
          mainRuns.some((run) => run.status === "waiting_user")
        ) {
          mainStatus = "waiting_user";
        } else if (mainRuns.some((run) => run.waiting && run.waitingBlocked)) {
          mainStatus = "waiting_blocked";
        } else if (mainRuns.some((run) => run.status === "unknown")) {
          mainStatus = "unknown";
        } else if (
          mainRuns.some((run) => !run.quiet && isWorking(run.status))
        ) {
          const activeMainRuns = mainRuns.filter(
            (run) => !run.quiet && isWorking(run.status),
          );
          if (
            activeMainRuns.length > 0 &&
            activeMainRuns.every((run) => Boolean(run.backgroundWaiting))
          ) {
            mainStatus = activeMainRuns.some((run) =>
              Boolean(run.backgroundQuiet),
            )
              ? "background_quiet"
              : "background";
          } else {
            mainStatus = "running";
          }
        } else if (
          mainRuns.some(
            (run) => !run.quiet && run.waiting && !run.waitingBlocked,
          )
        ) {
          mainStatus = "waiting";
        } else if (mainRuns.some((run) => !run.quiet && run.status === "paused")) {
          mainStatus = "paused";
        } else if (mainRuns.some((run) => !run.quiet && run.status === "queued")) {
          mainStatus = "queued";
        } else if (mainUnread) {
          mainStatus = "unread";
        }
        const mainWatch = mainSessionId
          ? sessionWatchesByHost?.get(hostId)?.get(mainSessionId)
          : undefined;
        const newChatDraftKey = draftChatId(agent.id);
        const mainDraftKey =
          mainConversation && draftKeys.has(mainConversation.id)
            ? mainConversation.id
            : canonicalMainChat && draftKeys.has(canonicalMainChat.id)
              ? canonicalMainChat.id
              : draftKeys.has(newChatDraftKey)
                ? newChatDraftKey
                : undefined;
        const mainHasDraft = Boolean(mainDraftKey);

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
        for (const chat of agentChats) {
          if (
            chat.id !== canonicalMainChat?.id &&
            !mainChats.has(chat.id) &&
            draftKeys.has(chat.id)
          ) {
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
        const childRuns = mainSessionId
          ? agentRuns.filter((run) => run.sessionId !== mainSessionId)
          : agentRuns;
        byKey.set(row.key, {
          row,
          chats: agentChats,
          mainConversation,
          mainStatus,
          mainUnread,
          mainDraftKey,
          mainHasDraft,
          mainWatch,
          conversations: agentConversations,
          entries,
          draftCount,
          watchCount,
          cleared: clearedByAgent.get(agent.id) ?? [],
          clearable: agentConversations
            .filter(({ canClear }) => canClear)
            .map(({ conversation }) => conversation),
          unread: agentActivity.some(
            (item) =>
              item.id !== mainSessionId &&
              isConversationUnread(item, readCursors[item.id] ?? 0),
          ),
          waiting: childRuns.filter(
            (run) =>
              run.status === "waiting_user" ||
              run.status === "unknown" ||
              run.waitingBlocked,
          ).length,
          working: childRuns.filter(
            (run) =>
              isWorking(run.status) || (run.waiting && !run.waitingBlocked),
          ).length,
        });
      }
    }

    return { byKey, totalCleared };
  }, [
    visibleRows,
    activitiesByHost,
    readCursorsByHost,
    protectedAttentionSessionsByHost,
    recent.byHost,
    draftKeysByHost,
    draftActivityByHost,
    sessionWatchesByHost,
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
  const captureScrollAnchor = useCallback(
    (agentKey: string | undefined, revealGroup: boolean) => {
      if (!agentKey) return;
      const panel = allPanelRef.current;
      if (!panel) return;
      const header = panel.querySelector<HTMLElement>(
        `[data-agent-id="${globalThis.CSS.escape(agentKey)}"] > .agent-contact`,
      );
      if (!header) return;
      const panelRect = panel.getBoundingClientRect();
      const headerRect = header.getBoundingClientRect();
      const visibleInPanel =
        headerRect.bottom > panelRect.top && headerRect.top < panelRect.bottom;
      pendingScrollAnchorRef.current = {
        agentKey,
        offset: visibleInPanel ? headerRect.top - panelRect.top : null,
        revealGroup,
      };
    },
    [],
  );

  useEffect(() => {
    if (
      !revealClearedRequest ||
      revealClearedRequest.nonce === lastRevealClearedRef.current
    )
      return;
    lastRevealClearedRef.current = revealClearedRequest.nonce;
    const keysToExpand =
      revealClearedRequest.agentKeys.length > 0
        ? revealClearedRequest.agentKeys
        : !attentionOpen && selected
          ? [selected]
          : [];
    captureScrollAnchor(keysToExpand[0] ?? selected, true);
    setFilter("all");
    setShowCleared(true);
    setClearedLimits({});
    setExpandedCleared(
      Object.fromEntries(keysToExpand.map((key) => [key, true])),
    );
    setLensCollapsed({});
  }, [
    revealClearedRequest,
    attentionOpen,
    selected,
    captureScrollAnchor,
    setFilter,
  ]);

  useLayoutEffect(() => {
    const anchor = pendingScrollAnchorRef.current;
    if (!anchor) return;
    pendingScrollAnchorRef.current = null;
    const panel = allPanelRef.current;
    if (!panel || panel.hidden) return;
    const group = panel.querySelector<HTMLElement>(
      `[data-agent-id="${globalThis.CSS.escape(anchor.agentKey)}"]`,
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
  }, [showingCleared, expandedCleared, lensCollapsed]);

  const closeClearedLens = useCallback(
    (restoreFocus = false, anchorAgentKey?: string) => {
      captureScrollAnchor(anchorAgentKey ?? selected, false);
      setShowCleared(false);
      setClearedLimits({});
      setExpandedCleared({});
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
        const selectedAgentKey =
          !attentionOpen && selected ? selected : undefined;
        captureScrollAnchor(selectedAgentKey, true);
        setShowCleared(true);
        setClearedLimits({});
        setExpandedCleared(
          selectedAgentKey ? { [selectedAgentKey]: true } : {},
        );
        setLensCollapsed({});
      } else {
        closeClearedLens();
      }
    },
    [attentionOpen, captureScrollAnchor, closeClearedLens, selected],
  );

  const revealAgentCleared = useCallback(
    (agentKey: string) => {
      captureScrollAnchor(agentKey, true);
      setFilter("all");
      setShowCleared(true);
      setExpandedCleared((current) =>
        showingCleared
          ? current[agentKey]
            ? current
            : { ...current, [agentKey]: true }
          : { [agentKey]: true },
      );
      setLensCollapsed((current) =>
        current[agentKey] ? { ...current, [agentKey]: false } : current,
      );
    },
    [captureScrollAnchor, setFilter, showingCleared],
  );

  function selectView(view: AgentView) {
    if (view === filter) return;
    setFilter(view);
    if (view !== "all" && showCleared) closeClearedLens();
  }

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
    (hostId: HostId, id: string, agentKey?: string) => {
      const fromClearedBlock =
        document.activeElement?.closest(".agent-cleared-block") !== null;
      const lastCleared = sidebarItems.totalCleared <= 1;
      recent.restoreConversation(hostId, id);
      if (lastCleared) {
        closeClearedLens(fromClearedBlock, agentKey);
        return;
      }
      if (fromClearedBlock) {
        requestAnimationFrame(() => {
          const target =
            sidebarRef.current?.querySelector<HTMLButtonElement>(
              `[data-session-id="${globalThis.CSS.escape(id)}"]`,
            ) ??
            (agentKey
              ? sidebarRef.current?.querySelector<HTMLButtonElement>(
                  `[data-agent-id="${globalThis.CSS.escape(agentKey)}"] .agent-select`,
                )
              : null) ??
            clearedToggleRef.current;
          target?.focus({ preventScroll: true });
        });
      }
    },
  );

  function unpinConversation(
    hostId: HostId,
    id: string,
    trigger: HTMLButtonElement,
  ) {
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
    recent.setPinned(hostId, id, false);
  }

  const discardDraft = useEventCallback(
    (hostId: HostId, key: string, agentKey?: string) => {
      const host = registry.getHost(hostId);
      clearComposerDraft((host?.draftPrefix ?? "") + key);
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
          (agentKey
            ? sidebarRef.current?.querySelector<HTMLButtonElement>(
                `.agent-list:not([hidden]) [data-agent-id="${globalThis.CSS.escape(agentKey)}"] .agent-select`,
              )
            : null);
        target?.focus({ preventScroll: true });
      });
    },
  );

  const handleActivityAction = useEventCallback(
    (
      hostId: HostId,
      conversation: Conversation,
      pinned: boolean,
      trigger: HTMLButtonElement,
    ) => {
      if (pinned) unpinConversation(hostId, conversation.id, trigger);
      else recent.clearConversations(hostId, [conversation]);
    },
  );

  const anyOverviewReady = overviewsByHost.size > 0;
  const targetOverviewEntry = filteredHost
    ? registry.overviews.get(filteredHost.id)
    : registry.localHost
      ? registry.overviews.get(registry.localHost.id)
      : registry.overviews.get(registry.defaultHost.id);
  const directoryLoading =
    !visibleRows.length &&
    !hiddenRows.length &&
    hostScope.activeHosts.length > 0 &&
    (filteredHost
      ? Boolean(targetOverviewEntry?.isPending && filteredHost.capabilities.online)
      : hostScope.activeHosts.some(
          (host) =>
            host.capabilities.online &&
            registry.overviews.get(host.id)?.isPending,
        ));
  const menuLabel = t(hasDevices ? "agents.sortFilter" : "agents.sort");

  const sensors = useSensors(
    // Only deliberate vertical movement should reorder this list; ignore click jitter.
    useSensor(MouseSensor, sidebarMouseSensorOptions),
    useSensor(TouchSensor, sidebarTouchSensorOptions),
    useSensor(KeyboardSensor, sidebarKeyboardSensorOptions),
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
        disabled={!anyOverviewReady}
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
      {onOpenAttention && secretaryEntry ? (
        <div className="sidebar-attention-wrap">
          <MasterSidebarCard
            entry={secretaryEntry}
            selected={selected === secretaryEntry.key}
            attentionCount={attentionCount}
            mainStatus={masterMainStatus}
            masterChatId={masterChatId}
            pendingItems={attentionItems ?? emptyAttentionItems}
            readCursors={readCursorsByHost.get(secretaryEntry.hostId)}
            activeSideSessionId={activeSideSessionId}
            onOpenAttention={handleOpenMasterAttention}
            onPreviewAttention={onPreviewAttention}
            onOpenProfile={handleOpenMasterProfile}
            onOpenSideItem={onOpenMasterSideItem}
            onMarkRead={markRead}
          />
        </div>
      ) : (
        onOpenAttention &&
        (attentionCount > 0 || attentionOpen) && (
          <div className="sidebar-attention-wrap">
            <button
              type="button"
              className="sidebar-attention-row"
              aria-current={attentionOpen ? "page" : undefined}
              title={t("attentionInbox.sidebarHint")}
              onClick={() => onOpenAttention()}
            >
              <Inbox
                className="size-4 shrink-0 text-muted-foreground"
                aria-hidden="true"
              />
              <span className="truncate">
                {t("attentionInbox.sidebarLabel")}
              </span>
              <span
                className="sidebar-attention-count"
                data-zero={attentionCount === 0 ? "true" : undefined}
              >
                {attentionCount}
              </span>
            </button>
          </div>
        )
      )}
      <div className="sidebar-filters">
        <TabsList variant="line" aria-label={t("agents.views")}>
          <TabsTrigger value="all">{t("agents.all")}</TabsTrigger>
          <TabsTrigger value="recent">{t("agents.recent")}</TabsTrigger>
        </TabsList>
        {(filter === "all" || hasDevices) && (
          <div className="sidebar-filter-actions min-w-0">
            {activeFilterChipLabel && (
              <Button
                size="xs"
                variant="secondary"
                className="min-w-0 max-w-24"
                title={activeFilterChipLabel}
                aria-label={t("hub.devices.showAll")}
                onClick={hostScope.selectAll}
              >
                <span className="truncate">{activeFilterChipLabel}</span>
                <X className="size-3" />
              </Button>
            )}
            {filter === "all" && pinnedOnly && pinnedCount > 0 && (
              <Button
                size="xs"
                variant="secondary"
                className="min-w-0 max-w-20"
                title={t("agents.pinnedOnly")}
                aria-label={t("agents.pinnedOnly")}
                onClick={() => setPinnedOnly(false)}
              >
                <Pin className="size-3 shrink-0" />
                <span className="truncate">{t("agents.pinnedChip")}</span>
                <X className="size-3 shrink-0" />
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
              <DropdownMenuContent align="end" className="min-w-48">
                {hasDevices && (
                  <>
                    <HostScopeMenuItems scope={hostScope} />
                    {filter === "all" && <DropdownMenuSeparator />}
                  </>
                )}
                {filter === "all" && (
                  <>
                    {(hasDevices || pinnedCount > 0) && (
                      <>
                        <DropdownMenuLabel>
                          {t("agents.displayOptions")}
                        </DropdownMenuLabel>
                        {hasDevices && (
                          <DropdownMenuCheckboxItem
                            checked={groupByDevice}
                            onSelect={(event) => event.preventDefault()}
                            onCheckedChange={(checked) =>
                              setGroupByDevice(Boolean(checked))
                            }
                          >
                            {t("agents.groupByDevice")}
                          </DropdownMenuCheckboxItem>
                        )}
                        {pinnedCount > 0 && (
                          <DropdownMenuCheckboxItem
                            checked={pinnedOnly}
                            onSelect={(event) => event.preventDefault()}
                            onCheckedChange={(checked) =>
                              setPinnedOnly(Boolean(checked))
                            }
                          >
                            {t("agents.pinnedOnly")}
                          </DropdownMenuCheckboxItem>
                        )}
                        <DropdownMenuSeparator />
                      </>
                    )}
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
                    {hiddenRows.length > 0 && (
                      <>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem
                          onSelect={() => setHiddenSectionOpen(true)}
                        >
                          <EyeOff className="size-3.5 text-muted-foreground" />
                          <span>
                            {t("agents.showHiddenAgents", {
                              count: hiddenRows.length,
                            })}
                          </span>
                        </DropdownMenuItem>
                      </>
                    )}
                  </>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
            {filter === "all" && (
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
            showLocalShared={showLocalShared}
            activitiesByHost={activitiesByHost}
            visible={visible && filter === "recent"}
            selectedHostId={selectedHostId}
            selected={selectedSessionId}
            selectedDraftKey={selectedDraftKey}
            draftKeysByHost={draftKeysByHost}
            draftActivityByHost={draftActivityByHost}
            readCursorsByHost={readCursorsByHost}
            protectedAttentionSessionsByHost={protectedAttentionSessionsByHost}
            sessionWatchesByHost={sessionWatchesByHost}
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
        overviewsByHost={overviewsByHost}
        sessionWatchesByHost={sessionWatchesByHost}
        recent={recent}
        readCursorsByHost={readCursorsByHost}
        markRead={markRead}
        markUnread={markUnread}
        clear={recent.clearConversations}
        restore={restoreConversation}
        revealCleared={revealAgentCleared}
        discardDraft={discardDraft}
        onTogglePinAgent={togglePinAgent}
        onHideAgent={handleHideAgent}
        onUnhideAgent={unhideAgent}
      />
    </Tabs>
  );

  function renderAgentRowItem(row: DirectoryRow, hideDeviceBadge = false) {
    const item = sidebarItems.byKey.get(row.key);
    if (!item) return null;
    const { hostId, key: agentKey } = row;
    const isRowHostSelected = hostId === selectedHostId;
    const activeSessionId =
      isRowHostSelected &&
      selectedSessionId &&
      (item.entries.some(
        (entry) =>
          entry.kind === "conversation" &&
          entry.item.conversation.id === selectedSessionId,
      ) ||
        (showingCleared &&
          item.cleared.some(
            (entry) => entry.conversation.id === selectedSessionId,
          )))
        ? selectedSessionId
        : undefined;
    const activeDraftKey =
      isRowHostSelected &&
      selectedDraftKey &&
      item.entries.some(
        (entry) =>
          entry.kind === "draft" && entry.draftKey === selectedDraftKey,
      )
        ? selectedDraftKey
        : undefined;
    const lensActive = showingCleared && item.cleared.length > 0;
    return (
      <AgentDirectoryGroup
        key={agentKey}
        t={t}
        locale={i18n.language}
        row={row}
        item={item}
        hasDevices={hasDevices}
        hideDeviceBadge={hideDeviceBadge}
        pinned={pinnedSet.has(agentKey)}
        layout={preferences.agentSidebarLayout}
        defaultExpanded={preferences.expandAgentActivity}
        selected={!attentionOpen && selected === agentKey}
        activeSessionId={activeSessionId}
        activeDraftKey={activeDraftKey}
        lensActive={lensActive}
        lensOpen={lensActive ? !lensCollapsed[agentKey] : undefined}
        muted={!expandedCleared[agentKey]}
        limit={clearedLimits[agentKey] ?? clearedPageSize}
        hostWarnings={autoClearWarningsByHost?.get(hostId)}
        hasOpenAttention={Boolean(onOpenAttention)}
        onChoose={stableOnChoose}
        onPreview={stableOnPreview}
        onOpen={stableOnOpen}
        onNewChat={stableOnNewChat}
        onOpenChat={stableOnOpenChat}
        onConversation={onConversation}
        onOpenAttention={stableOnOpenAttention}
        onClearConversations={recent.clearConversations}
        onRestore={restoreConversation}
        openMenu={openMenu}
        onActivityAction={handleActivityAction}
        onLensOpenChange={handleLensOpenChange}
        onMuteCleared={handleMuteCleared}
        onShowMoreCleared={handleShowMoreCleared}
      />
    );
  }

  function renderDirectory() {
    const groupedByDevice = groupByDevice && hasDevices;
    const deviceSections = groupedByDevice
      ? hostScope.activeHosts
          .map((host) => ({
            host,
            rows: visibleRows.filter((row) => row.hostId === host.id),
          }))
          .filter((entry) => entry.rows.length > 0)
      : [];

    return (
      <PressStableList>
        {directoryLoading && <Loading />}
        {targetOverviewEntry?.error && !visibleRows.length && (
          <ErrorNotice
            error={targetOverviewEntry.error}
            retry={() => void targetOverviewEntry.refetch()}
          />
        )}
        {groupedByDevice ? (
          <div className="agent-device-sections">
            {deviceSections.map(({ host, rows: hostRows }) => {
              const collapsed = Boolean(collapsedDevices[host.id]);
              const deviceName = hostDisplayName(host, t);
              const reconnecting = host.isRemote && !host.capabilities.online && host.reconnecting;
              const offline = host.isRemote && !host.capabilities.online && !host.reconnecting;
              return (
                <Collapsible
                  key={host.id}
                  open={!collapsed}
                  onOpenChange={() => toggleDeviceCollapsed(host.id)}
                  className="agent-device-section"
                >
                  <div className="agent-device-group-header">
                    <CollapsibleTrigger asChild>
                      <button
                        type="button"
                        className="agent-device-group-trigger"
                      >
                        <ChevronDown
                          className={cn(
                            "size-3.5 shrink-0 transition-transform",
                            collapsed && "-rotate-90",
                          )}
                          aria-hidden="true"
                        />
                        <HostIcon host={host} className="size-3.5 shrink-0" />
                        <span className="truncate">{deviceName}</span>
                        <span className="text-[11px] tabular-nums opacity-70">
                          {hostRows.length}
                        </span>
                        {reconnecting && (
                          <span className="text-[11px] opacity-70">
                            · {t("mcp.reconnecting")}
                          </span>
                        )}
                        {offline && (
                          <span className="text-[11px] opacity-70">
                            · {t("hub.device.status.offline")}
                          </span>
                        )}
                      </button>
                    </CollapsibleTrigger>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      className="agent-device-group-hide text-muted-foreground"
                      aria-label={t("agents.hideDevice")}
                      title={t("agents.hideDevice")}
                      onClick={() => hostScope.toggleHost(host.id)}
                    >
                      <EyeOff className="size-3" />
                    </Button>
                  </div>
                  <CollapsibleContent>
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
                          moveAgent(
                            String(active.id),
                            String(over.id),
                            hostRows,
                          );
                      }}
                    >
                      <SortableContext
                        items={hostRows.map((row) => row.key)}
                        strategy={verticalListSortingStrategy}
                      >
                        {hostRows.map((row) => renderAgentRowItem(row, true))}
                      </SortableContext>
                    </DndContext>
                  </CollapsibleContent>
                </Collapsible>
              );
            })}
          </div>
        ) : (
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
              {visibleRows.map((row) => renderAgentRowItem(row, false))}
            </SortableContext>
          </DndContext>
        )}
        {!directoryLoading &&
          !visibleRows.length &&
          !targetOverviewEntry?.error && (
            <div className="sidebar-empty flex flex-col items-center gap-2">
              <p>
                {hostScope.activeHosts.length === 0
                  ? t("agents.noDevicesSelected")
                  : hiddenRows.length > 0
                    ? t("agents.allHiddenInScope")
                    : filteredHost?.isRemote
                      ? !filteredHost.capabilities.online
                        ? t("hub.device.status.offline")
                        : "该设备尚未开放任何智能体，请在设备端「设置 → 远程与设备」中开放。"
                      : t("agents.first")}
              </p>
              {hostScope.activeHosts.length === 0 && (
                <Button
                  type="button"
                  size="xs"
                  variant="secondary"
                  onClick={hostScope.selectAll}
                >
                  {t("hub.devices.showAll")}
                </Button>
              )}
              {hostScope.activeHosts.length > 0 && hiddenRows.length > 0 && (
                <Button
                  type="button"
                  size="xs"
                  variant="secondary"
                  onClick={() => setHiddenSectionOpen(true)}
                >
                  {t("agents.showHiddenAgents", { count: hiddenRows.length })}
                </Button>
              )}
            </div>
          )}
        {hiddenRows.length > 0 && (
          <Collapsible
            open={hiddenSectionOpen}
            onOpenChange={setHiddenSectionOpen}
            className="agent-hidden-footer"
          >
            <div className="agent-hidden-header">
              <CollapsibleTrigger asChild>
                <button type="button" className="agent-hidden-trigger">
                  <EyeOff className="size-3.5 shrink-0" aria-hidden="true" />
                  <span className="truncate tabular-nums">
                    {t("agents.hiddenSectionFull", {
                      count: hiddenRows.length,
                    })}
                  </span>
                  <ChevronDown
                    className={cn(
                      "ms-auto size-3.5 shrink-0 transition-transform",
                      !hiddenSectionOpen && "-rotate-90",
                    )}
                    aria-hidden="true"
                  />
                </button>
              </CollapsibleTrigger>
            </div>
            <CollapsibleContent>
              <div className="agent-hidden-list">
                {hiddenRows.length > 1 && (
                  <div className="agent-hidden-actions">
                    <Button
                      type="button"
                      variant="ghost"
                      size="xs"
                      className="h-6 px-2 text-xs text-muted-foreground"
                      onClick={() =>
                        unhideAgents(hiddenRows.map((row) => row.key))
                      }
                    >
                      {t("agents.restoreAllHidden")}
                    </Button>
                  </div>
                )}
                {hiddenRows.map((row) => (
                  <div
                    key={row.key}
                    className={cn(
                      "agent-hidden-row",
                      !attentionOpen && selected === row.key && "selected",
                    )}
                    {...rowMenuHandlers((anchor) =>
                      openMenu(anchor, {
                        kind: "agent",
                        hostId: row.hostId,
                        agent: row.agent,
                        hasChats: false,
                        unread: [],
                        clearable: [],
                        clearedCount: 0,
                        hidden: true,
                      }),
                    )}
                  >
                    <button
                      type="button"
                      className="agent-hidden-open"
                      onClick={() => onChoose(row.key)}
                      title={
                        row.node
                          ? `${row.agent.name} · ${row.node.name}`
                          : row.agent.name
                      }
                    >
                      <HostProvider host={row.host}>
                        <AgentAvatar agent={row.agent} size="xs" />
                      </HostProvider>
                      <span className="truncate">{row.agent.name}</span>
                      {row.node && (
                        <span className="max-w-[45%] shrink-0 truncate text-[11px] text-muted-foreground">
                          {row.node.name}
                        </span>
                      )}
                    </button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      className="shrink-0 text-muted-foreground"
                      aria-label={t("agents.showInSidebar")}
                      title={t("agents.showInSidebar")}
                      onClick={() => unhideAgent(row.key)}
                    >
                      <Eye className="size-3.5" />
                    </Button>
                  </div>
                ))}
              </div>
            </CollapsibleContent>
          </Collapsible>
        )}
      </PressStableList>
    );
  }
});

const AgentDirectoryGroup = memo(function AgentDirectoryGroup({
  t,
  locale,
  row,
  item,
  hasDevices,
  hideDeviceBadge,
  pinned,
  layout,
  defaultExpanded,
  selected,
  activeSessionId,
  activeDraftKey,
  lensActive,
  lensOpen,
  muted,
  limit,
  hostWarnings,
  hasOpenAttention,
  onChoose,
  onPreview,
  onOpen,
  onNewChat,
  onOpenChat,
  onConversation,
  onOpenAttention,
  onClearConversations,
  onRestore,
  openMenu,
  onActivityAction,
  onLensOpenChange,
  onMuteCleared,
  onShowMoreCleared,
}: {
  t: TFunction;
  locale: string;
  row: DirectoryRow;
  item: {
    row: DirectoryRow;
    chats: ChatRecord[];
    mainConversation?: Conversation;
    mainStatus?: MasterChatStatus;
    mainUnread: boolean;
    mainDraftKey?: string;
    mainHasDraft: boolean;
    mainWatch?: SessionWatchSummary;
    conversations: Array<{
      conversation: Conversation;
      chat: ChatRecord;
      sourceBadge: ChatSourceBadge;
      title: string;
      unread: boolean;
      draftKey: string;
      hasDraft: boolean;
      watchSummary?: SessionWatchSummary;
      run?: WorkbenchOverview["runs"][number];
      pending: boolean;
      pinIndex?: number;
      canClear: boolean;
      canClearAfterRead: boolean;
    }>;
    entries: Array<
      | {
          kind: "draft";
          draftKey: string;
          agentId: string;
          chatId?: string;
          title: string;
        }
      | {
          kind: "conversation";
          item: {
            conversation: Conversation;
            chat: ChatRecord;
            sourceBadge: ChatSourceBadge;
            title: string;
            unread: boolean;
            draftKey: string;
            hasDraft: boolean;
            watchSummary?: SessionWatchSummary;
            run?: WorkbenchOverview["runs"][number];
            pending: boolean;
            pinIndex?: number;
            canClear: boolean;
            canClearAfterRead: boolean;
          };
        }
    >;
    draftCount: number;
    watchCount: number;
    cleared: Array<{
      conversation: Conversation;
      chat: ChatRecord;
      sourceBadge: ChatSourceBadge;
      title: string;
      watchSummary?: SessionWatchSummary;
      lastActivity: number;
    }>;
    clearable: Conversation[];
    unread: boolean;
    waiting: number;
    working: number;
  };
  hasDevices: boolean;
  hideDeviceBadge: boolean;
  pinned: boolean;
  layout: AgentSidebarLayout;
  defaultExpanded: boolean;
  selected: boolean;
  activeSessionId?: string;
  activeDraftKey?: string;
  lensActive: boolean;
  lensOpen?: boolean;
  muted: boolean;
  limit: number;
  hostWarnings?: ReadonlyMap<string, AutoClearEvaluation>;
  hasOpenAttention: boolean;
  onChoose: (agentKey: string) => void;
  onPreview: (agentKey: string) => void;
  onOpen: SidebarNavigation["onOpen"];
  onNewChat: SidebarNavigation["onNewChat"];
  onOpenChat: SidebarNavigation["onOpenChat"];
  onConversation: SidebarNavigation["onConversation"];
  onOpenAttention: (target?: { hostId?: HostId; agentId?: string }) => void;
  onClearConversations: MultiHostRecentState["clearConversations"];
  onRestore: (hostId: HostId, id: string, agentKey: string) => void;
  openMenu: (anchor: MenuAnchor, target: MenuTarget) => void;
  onActivityAction: (
    hostId: HostId,
    conversation: Conversation,
    pinned: boolean,
    trigger: HTMLButtonElement,
  ) => void;
  onLensOpenChange: (agentKey: string, expanded: boolean) => void;
  onMuteCleared: (agentKey: string, muted: boolean) => void;
  onShowMoreCleared: (agentKey: string, nextLimit: number) => void;
}) {
  const { hostId, host, agent, key: agentKey } = row;
  const caps = host.capabilities;
  const {
    chats,
    mainConversation,
    mainStatus,
    mainUnread,
    mainDraftKey,
    mainHasDraft,
    mainWatch,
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
  const visibleCleared = lensActive && !muted ? cleared.slice(0, limit) : [];
  const remainingCleared = Math.max(0, cleared.length - visibleCleared.length);
  const hasActive = entries.length > 0;
  const hasChildren = hasActive || lensActive;

  const handleChoose = useCallback(
    () => onChoose(agentKey),
    [onChoose, agentKey],
  );
  const handlePreview = useCallback(
    () => onPreview(agentKey),
    [onPreview, agentKey],
  );
  const handleProfile = useMemo(
    () =>
      caps.profile ? () => onOpen(toolTab("profile"), agentKey) : undefined,
    [caps.profile, onOpen, agentKey],
  );
  const handleChat = useCallback(
    () => onNewChat(hostId, agent.id),
    [onNewChat, hostId, agent.id],
  );
  const handleTerminal = useMemo(
    () =>
      caps.terminal && caps.online && !caps.draining
        ? () => onOpen(toolTab("terminal"), agentKey)
        : undefined,
    [caps.terminal, caps.online, caps.draining, onOpen, agentKey],
  );
  const handleClear = useMemo(
    () =>
      agentClearable.length > 0
        ? () => onClearConversations(hostId, agentClearable)
        : undefined,
    [agentClearable, onClearConversations, hostId],
  );
  const handlePendingClick = useMemo(
    () =>
      hasOpenAttention
        ? () => onOpenAttention({ hostId, agentId: agent.id })
        : undefined,
    [hasOpenAttention, onOpenAttention, hostId, agent.id],
  );
  const handleOpenChange = useMemo(
    () =>
      lensActive
        ? (expanded: boolean) => onLensOpenChange(agentKey, expanded)
        : undefined,
    [lensActive, onLensOpenChange, agentKey],
  );
  const handleMenu = useCallback(
    (anchor: MenuAnchor) =>
      openMenu(anchor, {
        kind: "agent",
        hostId,
        agent,
        hasChats: chats.length > 0,
        mainConversation,
        mainDraftKey,
        unread: [
          ...(mainConversation && mainUnread ? [mainConversation] : []),
          ...conversations
            .filter((entry) => entry.unread)
            .map((entry) => entry.conversation),
        ],
        clearable: agentClearable,
        clearedCount: cleared.length,
        pinned,
      }),
    [
      openMenu,
      hostId,
      agent,
      chats.length,
      mainConversation,
      mainDraftKey,
      mainUnread,
      conversations,
      agentClearable,
      cleared.length,
      pinned,
    ],
  );

  return (
    <AgentRow
      row={row}
      hasDevices={hasDevices}
      hideDeviceBadge={hideDeviceBadge}
      pinned={pinned}
      layout={layout}
      defaultExpanded={defaultExpanded}
      selected={selected}
      onPendingClick={handlePendingClick}
      open={lensOpen}
      onOpenChange={handleOpenChange}
      clearedOnly={!hasActive && lensActive}
      onMenu={handleMenu}
      onChoose={handleChoose}
      onPreview={handlePreview}
      onProfile={handleProfile}
      onChat={handleChat}
      onTerminal={handleTerminal}
      onClear={handleClear}
      mainStatus={mainStatus}
      mainHasDraft={mainHasDraft}
      mainWatch={mainWatch}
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
                hostId={hostId}
                host={host}
                draftKey={entry.draftKey}
                agentId={entry.agentId}
                chatId={entry.chatId}
                title={entry.title}
                selected={activeDraftKey === entry.draftKey}
                onOpenChat={onOpenChat}
                onNewChat={onNewChat}
                openMenu={openMenu}
              />
            ) : (
              <AgentActivityRow
                key={entry.item.conversation.id}
                t={t}
                hostId={hostId}
                host={host}
                conversation={entry.item.conversation}
                sourceBadge={entry.item.sourceBadge}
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
                canClearAfterRead={entry.item.canClearAfterRead}
                autoClearNotice={formatAutoClearWarning(
                  hostWarnings?.get(entry.item.conversation.id),
                  t,
                )}
                selected={activeSessionId === entry.item.conversation.id}
                onConversation={onConversation}
                openMenu={openMenu}
                onAction={onActivityAction}
              />
            ),
          )}
          {lensActive &&
            (muted ? (
              <li>
                <button
                  type="button"
                  className="agent-cleared-muted-bar"
                  aria-expanded={false}
                  onClick={() => onMuteCleared(agentKey, false)}
                >
                  <span className="truncate tabular-nums">
                    {t("agents.clearedHiddenCount", {
                      count: cleared.length,
                    })}
                  </span>
                  <span className="shrink-0">{t("agents.showCleared")}</span>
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
                    aria-expanded={true}
                    aria-label={t("agents.hideAgentCleared", {
                      name: agent.name,
                    })}
                    title={t("agents.hideAgentCleared", {
                      name: agent.name,
                    })}
                    onClick={() => onMuteCleared(agentKey, true)}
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
                      sourceBadge,
                      title,
                      watchSummary,
                      lastActivity,
                    }) => (
                      <AgentClearedRow
                        key={conversation.id}
                        t={t}
                        locale={locale}
                        hostId={hostId}
                        host={host}
                        agentKey={agentKey}
                        conversation={conversation}
                        sourceBadge={sourceBadge}
                        chatTitle={displayChatTitle(chat, t)}
                        title={title}
                        watchSummary={watchSummary}
                        lastActivity={lastActivity}
                        selected={activeSessionId === conversation.id}
                        onConversation={onConversation}
                        openMenu={openMenu}
                        onRestore={onRestore}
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
                    aria-label={t("agents.showMoreClearedConversations")}
                    onClick={(event) => {
                      const list = event.currentTarget
                        .closest(".agent-cleared-block")
                        ?.querySelector(".agent-cleared-list");
                      onShowMoreCleared(agentKey, limit + clearedPageSize);
                      requestAnimationFrame(() =>
                        list?.children
                          .item(limit)
                          ?.querySelector<HTMLButtonElement>("button")
                          ?.focus({ preventScroll: true }),
                      );
                    }}
                  >
                    <Plus className="size-3 shrink-0" aria-hidden="true" />
                    <span>{t("agents.showMoreClearedConversations")}</span>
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
});

const AgentClearedRow = memo(function AgentClearedRow({
  t,
  locale,
  hostId,
  host,
  agentKey,
  conversation,
  sourceBadge,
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
  hostId: HostId;
  host: HostRuntime;
  agentKey: string;
  conversation: Conversation;
  sourceBadge: ChatSourceBadge;
  chatTitle: string;
  title: string;
  watchSummary?: SessionWatchSummary;
  lastActivity: number;
  selected: boolean;
  onConversation: SidebarNavigation["onConversation"];
  openMenu: (anchor: MenuAnchor, target: MenuTarget) => void;
  onRestore: (hostId: HostId, id: string, agentKey: string) => void;
}) {
  const label = title || t("chat.topic");
  const restoreLabel = t("agents.restoreConversation");
  const time = formatClearedTime(conversation.clearedAt || lastActivity, locale);
  const watchLabel = formatSessionWatchLabel(watchSummary, t);
  const sourceLabel =
    sourceBadge !== "user"
      ? conversation.channel?.botName || chatSourceBadgeLabel(sourceBadge, t)
      : "";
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
          sourceLabel,
          conversation.kind === "topic" ? chatTitle : "",
          watchLabel,
          conversation.preview !== label ? conversation.preview : "",
        ]
          .filter(Boolean)
          .join("\n")}
        onClick={() => onConversation(hostId, conversation)}
        {...(host.capabilities.online &&
          conversationIntent(
            conversation.chatId,
            conversation.id,
            host.client,
          ))}
        {...rowMenuHandlers((anchor) =>
          openMenu(anchor, {
            kind: "conversation",
            hostId,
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
        onClick={() => onRestore(hostId, conversation.id, agentKey)}
      >
        <RotateCcw aria-hidden="true" />
      </Button>
    </li>
  );
});

const AgentDraftRow = memo(function AgentDraftRow({
  t,
  hostId,
  host,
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
  hostId: HostId;
  host: HostRuntime;
  draftKey: string;
  agentId: string;
  chatId?: string;
  title: string;
  selected: boolean;
  onOpenChat: SidebarNavigation["onOpenChat"];
  onNewChat: SidebarNavigation["onNewChat"];
  openMenu: (anchor: MenuAnchor, target: MenuTarget) => void;
}) {
  const draftSummary = useComposerDraftSummary(draftKey, host.draftPrefix);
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
        onClick={() =>
          chatId ? onOpenChat(hostId, chatId) : onNewChat(hostId, agentId)
        }
        {...rowMenuHandlers((anchor) =>
          openMenu(anchor, {
            kind: "draft",
            hostId,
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
  hostId,
  host,
  conversation,
  sourceBadge,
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
  canClearAfterRead,
  autoClearNotice,
  selected,
  onConversation,
  openMenu,
  onAction,
}: {
  t: TFunction;
  hostId: HostId;
  host: HostRuntime;
  conversation: Conversation;
  sourceBadge: ChatSourceBadge;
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
  canClearAfterRead: boolean;
  autoClearNotice?: string;
  selected: boolean;
  onConversation: SidebarNavigation["onConversation"];
  openMenu: (anchor: MenuAnchor, target: MenuTarget) => void;
  onAction: (
    hostId: HostId,
    conversation: Conversation,
    pinned: boolean,
    trigger: HTMLButtonElement,
  ) => void;
}) {
  const draftSummary = useComposerDraftSummary(
    hasDraft ? draftKey : undefined,
    host.draftPrefix,
  );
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
  const sourceLabel =
    sourceBadge !== "user"
      ? conversation.channel?.botName || chatSourceBadgeLabel(sourceBadge, t)
      : "";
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
        {...(host.capabilities.online &&
          conversationIntent(
            conversation.chatId,
            conversation.id,
            host.client,
          ))}
        title={[
          label,
          sourceLabel,
          conversation.kind === "topic" ? chatTitle : "",
          watchLabel,
          draftTitle,
          status,
          unread ? t("agents.unread") : "",
          showAutoClearNotice ? autoClearNotice : "",
        ]
          .filter(Boolean)
          .join("\n")}
        onClick={() => onConversation(hostId, conversation)}
        {...rowMenuHandlers((anchor) =>
          openMenu(anchor, {
            kind: "conversation",
            hostId,
            conversation,
            clearable: canClear,
            clearableAfterRead: canClearAfterRead,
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
            onAction(hostId, conversation, pinned, event.currentTarget)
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

function AgentProfileAvatar({
  name,
  onProfile,
  children,
}: {
  name: string;
  onProfile?: () => void;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  if (!onProfile) return children;
  const label = t("agents.openProfile", { name });
  return (
    <Button
      variant="ghost"
      className="agent-profile-trigger size-auto rounded-full border-0 p-0"
      aria-label={label}
      title={label}
      {...stopPropagation}
      onClick={(event) => {
        event.stopPropagation();
        onProfile();
      }}
    >
      {children}
    </Button>
  );
}

const AgentRow = memo(function AgentRow({
  row,
  hasDevices,
  hideDeviceBadge = false,
  pinned = false,
  layout,
  selected,
  open: controlledOpen,
  onOpenChange: controlledOpenChange,
  clearedOnly,
  mainStatus,
  mainHasDraft,
  mainWatch,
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
  hasDevices: boolean;
  hideDeviceBadge?: boolean;
  pinned?: boolean;
  layout: AgentSidebarLayout;
  selected: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  clearedOnly?: boolean;
  mainStatus?: MasterChatStatus;
  mainHasDraft?: boolean;
  mainWatch?: SessionWatchSummary;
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
  const { agent, node, host, key } = row;
  const name = node ? agent.name + " · " + node.name : agent.name;
  const workingLabel = t("agents.workingCount", { count: working });
  const draftCountLabel = t("agents.draftCount", { count: draftCount });
  const watchCountLabel = t("agents.watchCount", { count: watchCount });
  const pendingLabel = `${t("agents.pending")} ${waiting}`;
  const clearLabel = t("agents.clearAgentReadActivity", { name });
  const chatLabel = t("agents.openChat", { name });
  const terminalLabel = t("agents.openTerminal", { name });
  const moreLabel = t("agents.moreActions", { name });
  const [localOpen, setLocalOpen] = useState(defaultExpanded);
  const [trackedDefault, setTrackedDefault] = useState(defaultExpanded);
  if (trackedDefault !== defaultExpanded) {
    setTrackedDefault(defaultExpanded);
    setLocalOpen(defaultExpanded);
  }
  const open = controlledOpen ?? localOpen;
  const onOpenChange = controlledOpenChange ?? setLocalOpen;
  const hasCollapsedStatus =
    !(open && children) &&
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
          <AgentWorkingBars />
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
        <AgentMainCue
          status={mainStatus}
          hasDraft={mainHasDraft}
          watchSummary={mainWatch}
        />
        {pinned && (
          <Pin
            className="agent-pin-mark size-3 shrink-0 text-muted-foreground"
            role="img"
            aria-label={t("agents.pinnedBadge")}
          />
        )}
        {node && !hideDeviceBadge && (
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

  const avatar = (
    <HostProvider host={host}>
      <AgentAvatar agent={agent} />
    </HostProvider>
  );

  return (
    <Collapsible
      open={open}
      onOpenChange={onOpenChange}
      ref={setNodeRef}
      className={cn("agent-group", isDragging && "dragging")}
      data-agent-id={key}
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
          if (children && (!hasDevices || selected)) onOpenChange(!open);
        }}
        onPointerEnter={(event) => {
          if (isDragging || event.pointerType === "touch") return;
          const row = event.currentTarget;
          // Skimming across many remote agents should only warm the settled row.
          window.setTimeout(() => {
            if (row.matches(":hover")) onPreview?.();
          }, 100);
        }}
      >
        <AgentProfileAvatar name={name} onProfile={onProfile}>
          {avatar}
        </AgentProfileAvatar>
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

function hasUnclearedActivity(conversation: Conversation, cleared?: number) {
  return (
    hasSidebarActivity(conversation) &&
    !isConversationCleared(conversation, cleared)
  );
}
