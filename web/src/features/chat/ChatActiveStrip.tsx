import {
  lazy,
  memo,
  Suspense,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import {
  Activity,
  Archive,
  ArrowLeft,
  Check,
  ChevronDown,
  CircleDot,
  Columns2,
  EyeOff,
  Hash,
  Layers,
  List,
  Lock,
  MessageCircle,
  Pin,
  Plus,
  Search,
  SlidersHorizontal,
  X,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { useQueryClient } from "@tanstack/react-query";
import { canWriteHostNotes, useHost } from "@/api/hostContext";
import type { Overview } from "@/api/types.gen";
import {
  ActionContextMenu,
  rowMenuHandlers,
  type MenuAction,
  type MenuAnchor,
} from "@/components/ui/action-context-menu";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { ChatSourceIcon } from "@/components/workbench/ChatSourceIcon";
import type {
  ChatHistoryEntry,
  ChatSourceBadge,
  ChatSourceFilter,
  ChatSourceGroup,
} from "@/components/workbench/chatHistoryModel";
import { usePreferences } from "@/features/settings/Preferences";
import { binding, formatShortcut } from "@/features/settings/shortcuts";
import type { AddToNoteTarget } from "@/features/tasks/AddToNoteDialog";
import { cn } from "@/lib/utils";
import {
  RenameConversationDialog,
  type RenameTarget,
} from "./RenameConversationDialog";
import { formatCompactTime } from "./messageTime";
import { prefetchTopic } from "./queries";
import {
  EMPTY_TOPIC_FACETS,
  hasActiveTopicFacets,
  resolveChatStripDensity,
  type TopicFacetFilter,
  type TopicFilterCounts,
  type TopicStatusFilter,
  type UnifiedSessionSwitchGroups,
  type UnifiedSessionSwitchItem,
} from "./topicListModel";

const AddToNoteDialog = lazy(
  () => import("@/features/tasks/AddToNoteDialog"),
);

const FILTER_ICONS: Record<TopicStatusFilter, typeof List> = {
  all: List,
  active: CircleDot,
  running: Activity,
  cleared: Archive,
};

export type TopicSourceFacetOption = {
  id: ChatSourceGroup;
  count: number;
};

export type TopicChatFacetOption = {
  id: string;
  title: string;
  badge: ChatSourceBadge;
  count: number;
};

type ChipMenuState = {
  anchor: MenuAnchor;
  chatId: string;
  title: string;
  restoreTriggerFocus: boolean;
};

function StatusDot({
  running,
  waiting,
  unread,
}: {
  running: number | boolean;
  waiting: number | boolean;
  unread: number | boolean;
}) {
  if (running) {
    return (
      <span className="chat-active-dot is-running" aria-hidden="true" />
    );
  }
  if (waiting) {
    return (
      <span className="chat-active-dot is-attention" aria-hidden="true" />
    );
  }
  if (unread) {
    return <span className="chat-active-dot" aria-hidden="true" />;
  }
  return null;
}

let lastChatStripHeaderWidth: number | null = null;

function matchesQuery(q: string, fields: readonly (string | undefined)[]): boolean {
  if (!q) return true;
  return fields.some((field) => field && field.toLowerCase().includes(q));
}

const emptyFilteredSwitcher = {
  pinned: [] as readonly UnifiedSessionSwitchItem[],
  live: [] as readonly UnifiedSessionSwitchItem[],
  chats: [] as readonly ChatHistoryEntry[],
  quietChats: [] as readonly ChatHistoryEntry[],
};

export const ChatActiveStrip = memo(function ChatActiveStrip({
  agentName,
  currentChatId,
  currentChatTitle,
  currentChatBadge = "user",
  currentChatLocalOnly = false,
  currentChatRunning = false,
  currentChatWaiting = false,
  currentChatUnread = false,
  temporaryChatId,
  switchGroups,
  aggregateAll,
  canAggregate,
  draftActive = false,
  mainSessionId,
  mainSessionPinned = false,
  onToggleMainPin,
  onSelectAggregate,
  onSelectChat,
  onSelectTopic,
  onDetachChat,
  onPrefetchChat,
  onNewChat,
  onCancelDraft,
  onSearchMessages,
  showTopicFilters,
  filter,
  counts,
  onFilterChange,
  facets = EMPTY_TOPIC_FACETS,
  onFacetsChange,
  sourceFacetOptions = [],
  chatFacetOptions = [],
  pinnedFacetCount = 0,
  localOnlyFacetCount = 0,
  foldCleared,
  onFoldClearedChange,
}: {
  agentName: string;
  currentChatId: string;
  currentChatTitle: string;
  currentChatBadge?: ChatSourceBadge;
  currentChatLocalOnly?: boolean;
  currentChatRunning?: boolean;
  currentChatWaiting?: boolean;
  currentChatUnread?: boolean;
  temporaryChatId?: string;
  switchGroups: UnifiedSessionSwitchGroups;
  aggregateAll: boolean;
  canAggregate: boolean;
  draftActive?: boolean;
  mainSessionId?: string;
  mainSessionPinned?: boolean;
  onToggleMainPin?: (sessionId: string, pinned: boolean) => void;
  onSelectAggregate: () => void;
  onSelectChat?: (chatId: string, title: string) => void;
  onSelectTopic?: (sessionId: string) => void;
  onDetachChat?: (chatId: string, title: string) => void;
  onPrefetchChat?: (chatId: string) => void;
  onNewChat?: () => void;
  onCancelDraft?: () => void;
  onSearchMessages?: (trigger: HTMLElement | null) => void;
  showTopicFilters: boolean;
  filter: TopicStatusFilter;
  counts: TopicFilterCounts;
  onFilterChange: (next: TopicStatusFilter) => void;
  facets?: TopicFacetFilter;
  onFacetsChange?: (next: TopicFacetFilter) => void;
  sourceFacetOptions?: readonly TopicSourceFacetOption[];
  chatFacetOptions?: readonly TopicChatFacetOption[];
  pinnedFacetCount?: number;
  localOnlyFacetCount?: number;
  foldCleared: boolean;
  onFoldClearedChange: (next: boolean) => void;
}) {
  const { t, i18n } = useTranslation();
  const host = useHost();
  const queryClient = useQueryClient();
  const { preferences } = usePreferences();
  const searchShortcut = binding(preferences.shortcutOverrides, "search");
  const stripRef = useRef<HTMLDivElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const scopeTriggerRef = useRef<HTMLButtonElement>(null);
  const [headerWidth, setHeaderWidth] = useState<number | null>(
    () => lastChatStripHeaderWidth,
  );
  const [scopeOpen, setScopeOpen] = useState(false);
  const [facetOpen, setFacetOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [showQuiet, setShowQuiet] = useState(false);
  const [chipMenu, setChipMenu] = useState<ChipMenuState>();
  const [renaming, setRenaming] = useState<RenameTarget>();
  const [addingToNote, setAddingToNote] = useState<AddToNoteTarget>();

  const totalChatEntries =
    switchGroups.pinned.length +
    switchGroups.live.length +
    switchGroups.chats.length +
    switchGroups.quietChats.length;
  const isShowingAggregate = aggregateAll && canAggregate && !draftActive;
  const showActiveChats =
    !isShowingAggregate &&
    Boolean(onSelectChat) &&
    (totalChatEntries > 0 || canAggregate || draftActive);
  const showFilters = showTopicFilters && !draftActive;
  const showNewAction = Boolean(onNewChat && !draftActive);
  const showBackToAll =
    !isShowingAggregate && !draftActive && canAggregate && Boolean(onSelectChat);
  const showPinAction =
    !isShowingAggregate &&
    !draftActive &&
    Boolean(mainSessionId && onToggleMainPin);
  const showFacetButton =
    showFilters &&
    Boolean(onFacetsChange) &&
    (counts.cleared > 0 ||
      !foldCleared ||
      sourceFacetOptions.length > 1 ||
      chatFacetOptions.length > 1 ||
      pinnedFacetCount > 0 ||
      localOnlyFacetCount > 0 ||
      hasActiveTopicFacets(facets));
  const showSearchAction = Boolean(onSearchMessages && !draftActive);
  const hasVisibleStrip =
    showActiveChats || showFilters || showPinAction || showSearchAction;

  useLayoutEffect(() => {
    const el = stripRef.current;
    if (!el || !hasVisibleStrip) return;
    const syncWidth = (next: number) => {
      if (next <= 0) return;
      const rounded = Math.round(next);
      lastChatStripHeaderWidth = rounded;
      setHeaderWidth((prev) => (prev === rounded ? prev : rounded));
    };
    if (typeof ResizeObserver === "undefined") {
      syncWidth(el.getBoundingClientRect().width);
      return;
    }
    if (lastChatStripHeaderWidth === null) {
      syncWidth(el.getBoundingClientRect().width);
    }
    const observer = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width;
      if (width !== undefined) syncWidth(width);
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [hasVisibleStrip]);

  const allLabel = t("chat.activeChatsAll");
  const newChatLabel = t("workspace.newChat");

  const filterOptions = useMemo<
    readonly { id: TopicStatusFilter; label: string; count: number }[]
  >(
    () => [
      { id: "all", label: t("chat.topicFilter.all"), count: counts.all },
      {
        id: "active",
        label: t("chat.topicFilter.active"),
        count: counts.active,
      },
      {
        id: "running",
        label: t("chat.topicFilter.running"),
        count: counts.running,
      },
      {
        id: "cleared",
        label: t("chat.topicFilter.cleared"),
        count: counts.cleared,
      },
    ],
    [counts.active, counts.all, counts.cleared, counts.running, t],
  );

  const density = useMemo(
    () =>
      resolveChatStripDensity({
        headerWidth,
        showActiveChats,
        showFilters,
        hasFacetButton: showFacetButton,
        hasSearch: showSearchAction,
        hasPin: showPinAction,
        filterOptions,
      }),
    [
      filterOptions,
      headerWidth,
      showActiveChats,
      showFacetButton,
      showFilters,
      showPinAction,
      showSearchAction,
    ],
  );

  const normalizedQuery = query.trim().toLowerCase();
  const filteredSwitcher = useMemo(() => {
    if (!scopeOpen) return emptyFilteredSwitcher;
    const pinned = switchGroups.pinned.filter((item) =>
      matchesQuery(normalizedQuery, [
        item.title,
        item.preview,
        item.sourceLabel,
      ]),
    );
    const live = switchGroups.live.filter((item) =>
      matchesQuery(normalizedQuery, [
        item.title,
        item.preview,
        item.sourceLabel,
      ]),
    );
    const matchChat = (entry: ChatHistoryEntry) =>
      matchesQuery(normalizedQuery, [
        entry.title,
        entry.preview,
        entry.sourceLabel,
        ...entry.topicTitles,
      ]);
    const chats = switchGroups.chats.filter(matchChat);
    const quietChats = switchGroups.quietChats.filter(matchChat);
    return { pinned, live, chats, quietChats };
  }, [normalizedQuery, scopeOpen, switchGroups]);

  const facetsActive = hasActiveTopicFacets(facets);
  const activeFacetSummary = useMemo(() => {
    const parts: string[] = [];
    if (facets.source !== "all") {
      parts.push(t(`chatHistory.source.${facets.source}`));
    }
    if (facets.pinnedOnly) parts.push(t("chat.topicFilter.pinnedOnly"));
    if (facets.localOnly) parts.push(t("chat.topicFilter.localOnly"));
    if (facets.chatId) {
      const chatOpt = chatFacetOptions.find((c) => c.id === facets.chatId);
      if (chatOpt) parts.push(chatOpt.title);
    }
    return parts.join(" · ");
  }, [chatFacetOptions, facets, t]);

  if (!hasVisibleStrip) return null;

  const scopeCompact = density === "scope-compact";
  const scopeIconOnly =
    density === "scope-icon" ||
    density === "filters-icon" ||
    density === "filters-icon-bare";
  const filtersIconOnly =
    density === "filters-icon" || density === "filters-icon-bare";
  const hideFilterCounts = density === "filters-icon-bare";
  const showFacetLabel = density === "scope-full";

  const hasAnyRunning =
    switchGroups.pinned.some((item) => item.running) ||
    switchGroups.live.some((item) => item.running);
  const hasAnyWaiting =
    switchGroups.pinned.some((item) => item.waiting) ||
    switchGroups.live.some((item) => item.waiting);
  const hasAnyUnread =
    switchGroups.pinned.some((item) => item.unread) ||
    switchGroups.live.some((item) => item.unread);
  const totalLiveCount =
    switchGroups.pinned.filter((i) => i.running || i.waiting).length +
    switchGroups.live.filter((i) => i.running || i.waiting).length;

  const canSwitchScope =
    canAggregate ||
    switchGroups.pinned.length > 0 ||
    switchGroups.live.length > 0 ||
    switchGroups.chats.length > 1 ||
    switchGroups.quietChats.length > 0 ||
    showNewAction ||
    showSearchAction;
  const scopeTitle = isShowingAggregate ? allLabel : currentChatTitle;
  const isCurrentTemp =
    !isShowingAggregate &&
    !draftActive &&
    Boolean(temporaryChatId && temporaryChatId === currentChatId);

  const closeScope = () => {
    setScopeOpen(false);
    setQuery("");
    setShowQuiet(false);
  };

  const openChatMenu = (anchor: MenuAnchor, chatId: string, title: string) => {
    setScopeOpen(false);
    setChipMenu({
      anchor,
      chatId,
      title,
      restoreTriggerFocus: false,
    });
  };

  const chipMenuActions: (MenuAction | null)[] = [];
  if (chipMenu) {
    if (host.capabilities.canControl && host.capabilities.online) {
      chipMenuActions.push({
        id: "rename",
        label: t("agents.renameConversation") + "…",
        run: () =>
          setRenaming({
            chatId: chipMenu.chatId,
            title: chipMenu.title,
            trigger: chipMenu.anchor.trigger,
          }),
      });
    }
    const overview = queryClient.getQueryData<Overview>(["overview"]);
    const mainSession = overview?.conversations.find(
      (item) => item.chatId === chipMenu.chatId && item.kind === "main",
    );
    if (mainSession && canWriteHostNotes(host)) {
      chipMenuActions.push({
        id: "add-to-note",
        label: t("tasks.addToNote") + "…",
        run: () =>
          setAddingToNote({
            conversation: {
              id: mainSession.id,
              chatId: mainSession.chatId,
              kind: "chat",
              label: chipMenu.title,
              agentId: mainSession.agentId,
            },
            trigger: chipMenu.anchor.trigger,
          }),
      });
    }
    if (onDetachChat) {
      chipMenuActions.push(null, {
        id: "detach",
        label: t("chatHistory.openInOtherPane"),
        restoreFocus: false,
        run: () => onDetachChat(chipMenu.chatId, chipMenu.title),
      });
    }
  }

  const handleSelectSessionItem = (item: UnifiedSessionSwitchItem) => {
    if (item.kind === "topic" && onSelectTopic) {
      onSelectTopic(item.sessionId);
    } else {
      onSelectChat?.(item.chatId, item.title);
    }
    closeScope();
  };

  const handleSearchKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key !== "Enter") return;
    const firstSession =
      filteredSwitcher.pinned[0] ?? filteredSwitcher.live[0];
    if (firstSession) {
      event.preventDefault();
      handleSelectSessionItem(firstSession);
      return;
    }
    const firstChat =
      filteredSwitcher.chats[0] ??
      (showQuiet || normalizedQuery ? filteredSwitcher.quietChats[0] : undefined);
    if (firstChat) {
      event.preventDefault();
      onSelectChat?.(firstChat.chat.id, firstChat.title);
      closeScope();
    }
  };

  const renderSessionRow = (item: UnifiedSessionSwitchItem) => {
    const isCurrent =
      !draftActive &&
      !isShowingAggregate &&
      item.kind === "main" &&
      item.chatId === currentChatId;
    const timeText = formatCompactTime(item.lastActivityAt, i18n.language);
    const subText = [
      item.localOnly ? t("chat.switcher.localOnly") : "",
      item.sourceLabel,
      item.preview,
    ]
      .filter(Boolean)
      .join(" · ");
    return (
      <div
        key={item.sessionId}
        className={cn("chat-scope-row", isCurrent && "is-current")}
        data-chat-id={item.chatId}
        data-session-id={item.sessionId}
      >
        <button
          type="button"
          role="option"
          aria-selected={isCurrent}
          {...(item.kind === "main"
            ? rowMenuHandlers((anchor) =>
                openChatMenu(anchor, item.chatId, item.title),
              )
            : {})}
          className="chat-scope-row-main"
          title={item.title}
          onPointerDown={(event) => {
            if (event.button !== 0) return;
            if (item.kind === "topic") {
              prefetchTopic(item.sessionId, item.chatId, queryClient);
            } else {
              onPrefetchChat?.(item.chatId);
            }
          }}
          onMouseEnter={() => {
            if (item.kind === "topic") {
              prefetchTopic(item.sessionId, item.chatId, queryClient);
            } else {
              onPrefetchChat?.(item.chatId);
            }
          }}
          onClick={() => handleSelectSessionItem(item)}
        >
          <span className="chat-scope-row-icon">
            {item.localOnly ? (
              <Lock className="size-3.5" aria-hidden="true" />
            ) : item.pinned ? (
              <Pin className="size-3.5" aria-hidden="true" />
            ) : (
              <ChatSourceIcon badge={item.sourceBadge} size={13} />
            )}
          </span>
          <span className="chat-scope-row-body">
            <span className="chat-scope-row-title">{item.title}</span>
            {subText && <span className="chat-scope-row-sub">{subText}</span>}
          </span>
          <span className="chat-scope-row-trail tabular-nums">
            <StatusDot
              running={item.running}
              waiting={item.waiting}
              unread={item.unread}
            />
            {timeText && (
              <span className="chat-scope-row-count">{timeText}</span>
            )}
            {isCurrent && (
              <Check className="size-3 shrink-0" aria-hidden="true" />
            )}
          </span>
        </button>
        {onDetachChat && item.kind === "main" && (
          <button
            type="button"
            className="chat-scope-row-split"
            aria-label={t("chatHistory.openInOtherPane")}
            title={t("chatHistory.openInOtherPane")}
            onClick={() => {
              onDetachChat(item.chatId, item.title);
              closeScope();
            }}
          >
            <Columns2 className="size-3" aria-hidden="true" />
          </button>
        )}
      </div>
    );
  };

  const renderChatRow = (entry: ChatHistoryEntry) => {
    const isCurrent =
      !draftActive && !isShowingAggregate && entry.chat.id === currentChatId;
    const timeText = formatCompactTime(entry.lastActivityAt, i18n.language);
    const topicMeta =
      entry.topicCount > 0
        ? entry.activeTopicCount > 0
          ? t("chatHistory.topicsWithActive", {
              count: entry.topicCount,
              active: entry.activeTopicCount,
            })
          : t("chatHistory.topics", { count: entry.topicCount })
        : "";
    const subText = [entry.sourceLabel, topicMeta, entry.preview]
      .filter(Boolean)
      .join(" · ");
    return (
      <div
        key={entry.chat.id}
        className={cn("chat-scope-row", isCurrent && "is-current")}
        data-chat-id={entry.chat.id}
      >
        <button
          type="button"
          role="option"
          aria-selected={isCurrent}
          {...rowMenuHandlers((anchor) =>
            openChatMenu(anchor, entry.chat.id, entry.title),
          )}
          className="chat-scope-row-main"
          title={entry.title}
          onPointerDown={(event) => {
            if (event.button === 0) onPrefetchChat?.(entry.chat.id);
          }}
          onMouseEnter={() => onPrefetchChat?.(entry.chat.id)}
          onClick={() => {
            onSelectChat?.(entry.chat.id, entry.title);
            closeScope();
          }}
        >
          <span className="chat-scope-row-icon">
            {entry.chat.localOnly ? (
              <Lock className="size-3.5" aria-hidden="true" />
            ) : (
              <ChatSourceIcon badge={entry.sourceBadge} size={13} />
            )}
          </span>
          <span className="chat-scope-row-body">
            <span className="chat-scope-row-title">{entry.title}</span>
            {subText && <span className="chat-scope-row-sub">{subText}</span>}
          </span>
          <span className="chat-scope-row-trail tabular-nums">
            <StatusDot
              running={entry.status === "running"}
              waiting={entry.status === "waiting_user"}
              unread={entry.unread}
            />
            {timeText && (
              <span className="chat-scope-row-count">{timeText}</span>
            )}
            {isCurrent && (
              <Check className="size-3 shrink-0" aria-hidden="true" />
            )}
          </span>
        </button>
        {onDetachChat && (
          <button
            type="button"
            className="chat-scope-row-split"
            aria-label={t("chatHistory.openInOtherPane")}
            title={t("chatHistory.openInOtherPane")}
            onClick={() => {
              onDetachChat(entry.chat.id, entry.title);
              closeScope();
            }}
          >
            <Columns2 className="size-3" aria-hidden="true" />
          </button>
        )}
      </div>
    );
  };

  const visibleQuietChats =
    showQuiet || Boolean(normalizedQuery) ? filteredSwitcher.quietChats : [];
  const hasAnySwitcherMatch =
    (canAggregate && !normalizedQuery) ||
    filteredSwitcher.pinned.length > 0 ||
    filteredSwitcher.live.length > 0 ||
    filteredSwitcher.chats.length > 0 ||
    visibleQuietChats.length > 0;

  const canResetFacets = facetsActive || !foldCleared;

  return (
    <>
      <div
        ref={stripRef}
        data-density={density}
        className={cn(
          "chat-active-strip",
          showFilters && "has-filters",
          !showActiveChats && showFilters && "is-filters-only",
        )}
      >
        <div
          className="chat-active-strip-grid"
          role={showActiveChats ? "navigation" : undefined}
          aria-label={showActiveChats ? t("chat.activeChatsSwitch") : undefined}
        >
          {showActiveChats && (
            <div className="chat-active-scope">
              {showBackToAll && (
                <button
                  type="button"
                  className="chat-active-icon-btn"
                  aria-label={t("chat.switcher.backToAll")}
                  title={t("chat.switcher.backToAll")}
                  onClick={onSelectAggregate}
                >
                  <ArrowLeft className="size-3.5" aria-hidden="true" />
                </button>
              )}
              {draftActive ? (
                <span
                  className="chat-active-chip is-current is-draft"
                  aria-current="page"
                >
                  <MessageCircle
                    className="size-3 shrink-0 opacity-75"
                    aria-hidden="true"
                  />
                  <span className="chat-active-chip-title">{newChatLabel}</span>
                  {onCancelDraft && (
                    <button
                      type="button"
                      className="chat-active-draft-close"
                      aria-label={t("workspace.closeTab", {
                        title: newChatLabel,
                      })}
                      onClick={onCancelDraft}
                    >
                      <X className="size-2.5" aria-hidden="true" />
                    </button>
                  )}
                </span>
              ) : scopeTitle ? (
                canSwitchScope ? (
                  <Popover
                    open={scopeOpen}
                    onOpenChange={(next) => {
                      setScopeOpen(next);
                      if (!next) {
                        setQuery("");
                        setShowQuiet(false);
                      }
                    }}
                  >
                    <PopoverTrigger asChild>
                      <button
                        ref={scopeTriggerRef}
                        type="button"
                        className={cn(
                          "chat-scope-trigger",
                          scopeIconOnly && "is-icon-only",
                          isCurrentTemp && "is-temp",
                        )}
                        aria-haspopup="dialog"
                        aria-label={`${t("chat.activeChatsSwitch")}: ${scopeTitle}`}
                        title={
                          isShowingAggregate
                            ? `${allLabel} — ${t("chat.activeChatsAllDesc")}`
                            : scopeTitle
                        }
                      >
                        {isShowingAggregate ? (
                          <Layers
                            className="size-3 shrink-0 opacity-75"
                            aria-hidden="true"
                          />
                        ) : currentChatLocalOnly ? (
                          <Lock
                            className="size-3 shrink-0 opacity-75"
                            aria-hidden="true"
                          />
                        ) : (
                          <ChatSourceIcon
                            badge={currentChatBadge}
                            size={12}
                            className="shrink-0 opacity-75"
                          />
                        )}
                        {!scopeIconOnly && (
                          <span className="chat-scope-trigger-title">
                            {scopeTitle}
                          </span>
                        )}
                        <StatusDot
                          running={
                            isShowingAggregate
                              ? hasAnyRunning
                              : currentChatRunning
                          }
                          waiting={
                            isShowingAggregate
                              ? hasAnyWaiting
                              : currentChatWaiting
                          }
                          unread={
                            isShowingAggregate
                              ? hasAnyUnread
                              : currentChatUnread
                          }
                        />
                        {!scopeIconOnly &&
                          !scopeCompact &&
                          isShowingAggregate &&
                          totalLiveCount > 0 && (
                            <span className="chat-scope-trigger-count tabular-nums">
                              {totalLiveCount}
                            </span>
                          )}
                        <ChevronDown
                          className="chat-scope-trigger-chev size-3 shrink-0"
                          aria-hidden="true"
                        />
                      </button>
                    </PopoverTrigger>
                    {scopeOpen && (
                      <PopoverContent
                        align="start"
                        sideOffset={5}
                        className="chat-scope-popover"
                        aria-label={t("chatHistory.label", { name: agentName })}
                        onOpenAutoFocus={(event) => {
                          event.preventDefault();
                          searchInputRef.current?.focus({ preventScroll: true });
                        }}
                      >
                      <div className="chat-scope-search">
                        <Search
                          className="size-3.5 shrink-0 text-muted-foreground"
                          aria-hidden="true"
                        />
                        <input
                          ref={searchInputRef}
                          type="text"
                          value={query}
                          aria-label={t("chat.switcher.placeholder")}
                          placeholder={t("chat.switcher.placeholder")}
                          className="chat-scope-search-input"
                          onChange={(e) => setQuery(e.target.value)}
                          onKeyDown={handleSearchKeyDown}
                        />
                        {query ? (
                          <button
                            type="button"
                            className="chat-scope-search-clear"
                            aria-label={t("chatHistory.clearFilter")}
                            onClick={() => {
                              setQuery("");
                              searchInputRef.current?.focus({
                                preventScroll: true,
                              });
                            }}
                          >
                            <X className="size-3" aria-hidden="true" />
                          </button>
                        ) : (
                          <span className="chat-scope-agent-tag">
                            {agentName}
                          </span>
                        )}
                      </div>
                      <div className="chat-scope-list" role="listbox">
                        {canAggregate && !normalizedQuery && (
                          <div
                            className={cn(
                              "chat-scope-row",
                              isShowingAggregate && "is-current",
                            )}
                          >
                            <button
                              type="button"
                              role="option"
                              aria-selected={isShowingAggregate}
                              className="chat-scope-row-main"
                              onClick={() => {
                                onSelectAggregate();
                                closeScope();
                              }}
                            >
                              <span className="chat-scope-row-icon">
                                <Layers
                                  className="size-3.5"
                                  aria-hidden="true"
                                />
                              </span>
                              <span className="chat-scope-row-body">
                                <span className="chat-scope-row-title">
                                  {allLabel}
                                </span>
                                <span className="chat-scope-row-sub">
                                  {t("chat.activeChatsAllDesc")}
                                </span>
                              </span>
                              <span className="chat-scope-row-trail tabular-nums">
                                <StatusDot
                                  running={hasAnyRunning}
                                  waiting={hasAnyWaiting}
                                  unread={hasAnyUnread}
                                />
                                {totalLiveCount > 0 && (
                                  <span className="chat-scope-row-count">
                                    {totalLiveCount}
                                  </span>
                                )}
                                {isShowingAggregate && (
                                  <Check
                                    className="size-3 shrink-0"
                                    aria-hidden="true"
                                  />
                                )}
                              </span>
                            </button>
                          </div>
                        )}
                        {filteredSwitcher.pinned.length > 0 && (
                          <>
                            <div className="chat-scope-section-label tabular-nums">
                              {t("chat.switcher.sectionPinned")} ·{" "}
                              {filteredSwitcher.pinned.length}
                            </div>
                            {filteredSwitcher.pinned.map(renderSessionRow)}
                          </>
                        )}
                        {filteredSwitcher.live.length > 0 && (
                          <>
                            <div className="chat-scope-section-label tabular-nums">
                              {t("chat.switcher.sectionLive")} ·{" "}
                              {filteredSwitcher.live.length}
                            </div>
                            {filteredSwitcher.live.map(renderSessionRow)}
                          </>
                        )}
                        {filteredSwitcher.chats.length > 0 && (
                          <>
                            <div className="chat-scope-section-label tabular-nums">
                              {t("chat.switcher.sectionChats")} ·{" "}
                              {filteredSwitcher.chats.length}
                            </div>
                            {filteredSwitcher.chats.map(renderChatRow)}
                          </>
                        )}
                        {!showQuiet &&
                          !normalizedQuery &&
                          filteredSwitcher.quietChats.length > 0 && (
                            <button
                              type="button"
                              className="chat-scope-quiet-btn"
                              onClick={() => setShowQuiet(true)}
                            >
                              <EyeOff
                                className="size-3 shrink-0"
                                aria-hidden="true"
                              />
                              <span>
                                {t("chatHistory.showQuiet", {
                                  count: filteredSwitcher.quietChats.length,
                                })}
                              </span>
                            </button>
                          )}
                        {visibleQuietChats.map(renderChatRow)}
                        {!hasAnySwitcherMatch && (
                          <div className="chat-scope-empty">
                            <p>{t("chatHistory.emptyFiltered")}</p>
                          </div>
                        )}
                      </div>
                      {(showNewAction || showSearchAction) && (
                        <div className="chat-scope-footer is-split">
                          {showNewAction && (
                            <button
                              type="button"
                              className="chat-scope-footer-btn"
                              onClick={() => {
                                closeScope();
                                onNewChat?.();
                              }}
                            >
                              <Plus
                                className="size-3.5 shrink-0 opacity-75"
                                aria-hidden="true"
                              />
                              <span>{newChatLabel}</span>
                            </button>
                          )}
                          {showSearchAction && (
                            <button
                              type="button"
                              className="chat-scope-footer-btn is-end"
                              onClick={() => {
                                const trigger = scopeTriggerRef.current;
                                closeScope();
                                onSearchMessages?.(trigger);
                              }}
                            >
                              <Search
                                className="size-3 shrink-0 opacity-75"
                                aria-hidden="true"
                              />
                              <span>{t("chatHistory.searchAllMessages")}</span>
                              {searchShortcut && (
                                <kbd className="chat-scope-kbd">
                                  {formatShortcut(searchShortcut)}
                                </kbd>
                              )}
                            </button>
                          )}
                        </div>
                      )}
                      </PopoverContent>
                    )}
                  </Popover>
                ) : (
                  <span
                    className={cn(
                      "chat-scope-trigger is-static",
                      scopeIconOnly && "is-icon-only",
                    )}
                    title={scopeTitle}
                  >
                    <ChatSourceIcon
                      badge={currentChatBadge}
                      size={12}
                      className="shrink-0 opacity-75"
                    />
                    {!scopeIconOnly && (
                      <span className="chat-scope-trigger-title">
                        {scopeTitle}
                      </span>
                    )}
                  </span>
                )
              ) : null}
            </div>
          )}

          {showFilters && (
            <div className="chat-active-filters">
              <div className="chat-topic-filter-scroll">
                <ToggleGroup
                  type="single"
                  size="sm"
                  spacing={0.5}
                  value={filter}
                  aria-label={t("chat.topicFilter.ariaLabel")}
                  className="chat-topic-filter-group"
                  onValueChange={(value) => {
                    if (value) onFilterChange(value as TopicStatusFilter);
                  }}
                >
                  {filterOptions.map((option) => {
                    const Icon = FILTER_ICONS[option.id];
                    const itemTitle = `${option.label} · ${option.count}`;
                    return (
                      <ToggleGroupItem
                        key={option.id}
                        value={option.id}
                        className="chat-topic-filter-item"
                        aria-label={`${option.label} ${option.count}`}
                        title={filtersIconOnly ? itemTitle : undefined}
                      >
                        {filtersIconOnly ? (
                          <Icon
                            className="size-3 shrink-0"
                            aria-hidden="true"
                          />
                        ) : (
                          <span>{option.label}</span>
                        )}
                        {!hideFilterCounts && (
                          <span className="chat-topic-filter-count tabular-nums">
                            {option.count}
                          </span>
                        )}
                      </ToggleGroupItem>
                    );
                  })}
                </ToggleGroup>
              </div>
            </div>
          )}

          {(showPinAction || showFacetButton || showSearchAction) && (
            <div className="chat-active-actions">
              {showPinAction && mainSessionId && (
                <button
                  type="button"
                  className={cn(
                    "chat-active-icon-btn",
                    mainSessionPinned && "is-active",
                  )}
                  aria-pressed={mainSessionPinned}
                  aria-label={t(
                    mainSessionPinned
                      ? "agents.unpinConversation"
                      : "chat.pinTopic",
                  )}
                  title={t(
                    mainSessionPinned
                      ? "agents.unpinConversation"
                      : "chat.pinTopic",
                  )}
                  onClick={() =>
                    onToggleMainPin?.(mainSessionId, !mainSessionPinned)
                  }
                >
                  <Pin
                    className={cn(
                      "size-3.5",
                      mainSessionPinned && "fill-current",
                    )}
                    aria-hidden="true"
                  />
                </button>
              )}

              {showFacetButton && onFacetsChange && (
                <Popover open={facetOpen} onOpenChange={setFacetOpen}>
                  <div className="chat-facet-trigger-wrap">
                    <PopoverTrigger asChild>
                      <button
                        type="button"
                        className={cn(
                          "chat-facet-trigger",
                          !showFacetLabel && "is-icon-only",
                          facetsActive && "is-active",
                        )}
                        aria-haspopup="dialog"
                        aria-label={t("chat.topicFilter.moreAria")}
                        title={
                          facetsActive
                            ? `${t("chat.topicFilter.more")}: ${activeFacetSummary}`
                            : t("chat.topicFilter.moreAria")
                        }
                      >
                        <SlidersHorizontal
                          className="size-3 shrink-0"
                          aria-hidden="true"
                        />
                        {showFacetLabel && (
                          <span className="chat-facet-trigger-label">
                            {facetsActive
                              ? activeFacetSummary
                              : t("chat.topicFilter.more")}
                          </span>
                        )}
                        {!showFacetLabel && facetsActive && (
                          <span
                            className="chat-facet-active-dot"
                            aria-hidden="true"
                          />
                        )}
                      </button>
                    </PopoverTrigger>
                    {showFacetLabel && facetsActive && (
                      <button
                        type="button"
                        className="chat-facet-clear-inline"
                        aria-label={t("chat.topicFilter.clear")}
                        title={t("chat.topicFilter.clear")}
                        onClick={() => onFacetsChange(EMPTY_TOPIC_FACETS)}
                      >
                        <X className="size-2.5" aria-hidden="true" />
                      </button>
                    )}
                  </div>
                  {facetOpen && (
                    <PopoverContent
                      align="end"
                      sideOffset={5}
                      className="chat-facet-popover"
                      aria-label={t("chat.topicFilter.moreAria")}
                    >
                    <div className="chat-facet-body">
                      {sourceFacetOptions.length > 1 && (
                        <div className="chat-facet-section">
                          <div className="chat-scope-section-label">
                            {t("chat.topicFilter.sourceLabel")}
                          </div>
                          <ToggleGroup
                            type="single"
                            size="sm"
                            value={facets.source}
                            aria-label={t("chat.topicFilter.sourceLabel")}
                            className="chat-facet-chip-group"
                            onValueChange={(value) => {
                              if (value) {
                                onFacetsChange({
                                  ...facets,
                                  source: value as ChatSourceFilter,
                                });
                              }
                            }}
                          >
                            <ToggleGroupItem
                              value="all"
                              className="chat-facet-chip"
                            >
                              {t("chatHistory.source.all")}
                            </ToggleGroupItem>
                            {sourceFacetOptions.map((opt) => (
                              <ToggleGroupItem
                                key={opt.id}
                                value={opt.id}
                                className="chat-facet-chip"
                              >
                                <span>
                                  {t(`chatHistory.source.${opt.id}`)}
                                </span>
                                <span className="chat-facet-chip-count tabular-nums">
                                  {opt.count}
                                </span>
                              </ToggleGroupItem>
                            ))}
                          </ToggleGroup>
                        </div>
                      )}

                      {(pinnedFacetCount > 0 ||
                        localOnlyFacetCount > 0 ||
                        facets.pinnedOnly ||
                        facets.localOnly) && (
                        <div className="chat-facet-section">
                          <div className="chat-scope-section-label">
                            {t("chat.topicFilter.attrsLabel")}
                          </div>
                          <div className="chat-facet-chip-group">
                            {(pinnedFacetCount > 0 || facets.pinnedOnly) && (
                              <button
                                type="button"
                                aria-pressed={facets.pinnedOnly}
                                className={cn(
                                  "chat-facet-chip",
                                  facets.pinnedOnly && "is-on",
                                )}
                                onClick={() =>
                                  onFacetsChange({
                                    ...facets,
                                    pinnedOnly: !facets.pinnedOnly,
                                  })
                                }
                              >
                                <Pin className="size-3" aria-hidden="true" />
                                <span>{t("chat.topicFilter.pinnedOnly")}</span>
                                <span className="chat-facet-chip-count tabular-nums">
                                  {pinnedFacetCount}
                                </span>
                              </button>
                            )}
                            {(localOnlyFacetCount > 0 || facets.localOnly) && (
                              <button
                                type="button"
                                aria-pressed={facets.localOnly}
                                className={cn(
                                  "chat-facet-chip",
                                  facets.localOnly && "is-on",
                                )}
                                onClick={() =>
                                  onFacetsChange({
                                    ...facets,
                                    localOnly: !facets.localOnly,
                                  })
                                }
                              >
                                <Lock className="size-3" aria-hidden="true" />
                                <span>{t("chat.topicFilter.localOnly")}</span>
                                <span className="chat-facet-chip-count tabular-nums">
                                  {localOnlyFacetCount}
                                </span>
                              </button>
                            )}
                          </div>
                        </div>
                      )}

                      {isShowingAggregate && chatFacetOptions.length > 1 && (
                        <div className="chat-facet-section">
                          <div className="chat-scope-section-label">
                            {t("chat.topicFilter.chatsLabel")}
                          </div>
                          <div className="chat-facet-chip-group">
                            {chatFacetOptions.map((opt) => {
                              const selected = facets.chatId === opt.id;
                              return (
                                <button
                                  key={opt.id}
                                  type="button"
                                  aria-pressed={selected}
                                  title={opt.title}
                                  className={cn(
                                    "chat-facet-chip",
                                    selected && "is-on",
                                  )}
                                  onClick={() =>
                                    onFacetsChange({
                                      ...facets,
                                      chatId: selected ? undefined : opt.id,
                                    })
                                  }
                                >
                                  <Hash
                                    className="size-2.5 opacity-65"
                                    aria-hidden="true"
                                  />
                                  <span className="max-w-36 truncate">
                                    {opt.title}
                                  </span>
                                  <span className="chat-facet-chip-count tabular-nums">
                                    {opt.count}
                                  </span>
                                </button>
                              );
                            })}
                          </div>
                        </div>
                      )}

                      <div className="chat-facet-section">
                        <div className="chat-scope-section-label">
                          {t("chat.topicFilter.displayLabel")}
                        </div>
                        <label className="chat-facet-switch-row">
                          <span className="chat-facet-switch-text">
                            {t("chat.topicFilter.foldCleared")}
                          </span>
                          <Switch
                            size="sm"
                            checked={foldCleared}
                            onCheckedChange={onFoldClearedChange}
                            aria-label={t("chat.topicFilter.foldCleared")}
                          />
                        </label>
                      </div>
                    </div>

                    {canResetFacets && (
                      <div className="chat-scope-footer">
                        <button
                          type="button"
                          className="chat-scope-footer-btn"
                          onClick={() => {
                            onFacetsChange(EMPTY_TOPIC_FACETS);
                            onFoldClearedChange(true);
                          }}
                        >
                          <span>{t("chat.topicFilter.reset")}</span>
                        </button>
                      </div>
                    )}
                    </PopoverContent>
                  )}
                </Popover>
              )}

              {showSearchAction && (
                <button
                  type="button"
                  className="chat-active-icon-btn"
                  aria-label={t("chatHistory.searchAllMessages")}
                  title={
                    searchShortcut
                      ? `${t("chatHistory.searchAllMessages")} (${formatShortcut(searchShortcut)})`
                      : t("chatHistory.searchAllMessages")
                  }
                  onClick={(event) => onSearchMessages?.(event.currentTarget)}
                >
                  <Search className="size-3.5" aria-hidden="true" />
                </button>
              )}
            </div>
          )}
        </div>
      </div>

      {chipMenu && (
        <ActionContextMenu
          point={chipMenu.anchor}
          label={chipMenu.title}
          actions={chipMenuActions}
          onClose={(restoreFocus) => {
            const shouldRestore =
              restoreFocus && chipMenu.restoreTriggerFocus;
            const trigger = chipMenu.anchor.trigger;
            setChipMenu(undefined);
            if (shouldRestore && trigger.isConnected) {
              trigger.focus({ preventScroll: true });
            }
          }}
        />
      )}
      {renaming && (
        <RenameConversationDialog
          target={renaming}
          onClose={() => setRenaming(undefined)}
        />
      )}
      {addingToNote && (
        <Suspense fallback={null}>
          <AddToNoteDialog
            target={addingToNote}
            onClose={() => setAddingToNote(undefined)}
          />
        </Suspense>
      )}
    </>
  );
});
