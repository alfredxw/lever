import { useTranslation } from "react-i18next";
import {
  memo,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useInfiniteQuery, useMutation, useQuery } from "@tanstack/react-query";
import { ArrowLeft, MessageCircle, Monitor } from "lucide-react";
import { toast } from "sonner";
import { active, APIError } from "@/api/client";
import { pickFresherRun } from "@/api/runProgress";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  Chat as ChatRecord,
  ChatDelegations,
  Comparison,
  ContextReset,
  DelegatedRun,
  DelegationTarget,
  MessageQuote,
  Request,
  Run,
  Session,
  SessionView,
  TaskNoteSummary,
  TimelineEntry,
} from "@/api/types.gen";
import {
  buildChatHistory,
  classifyChatSource,
  classifySessionSource,
  type ChatSourceGroup,
} from "@/components/workbench/chatHistoryModel";
import { hasAgentSessions } from "@/components/workbench/chatHubModel";
import type {
  ChatHubMode,
  ChatHubPatch,
} from "@/components/workbench/useWorkspaces";
import { chatSourceBadgeLabel } from "@/components/workbench/ChatSourceIcon";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@/components/ui/empty";
import {
  type MessagePositions,
  MessageScrollerItem,
  MessageScrollerProvider,
  MessageTimeline,
  useFloatingDockHeight,
  useMessageScroller,
} from "@/components/ui/message-scroller";
import {
  isSavedMessagePositionFresh,
  resolveVisibleReadCursor,
} from "@/components/ui/messageScrollerState";
import { ErrorNotice, Loading } from "@/components/common";
import { useConversationContentReady } from "@/components/workbench/useConversationSwitchGate";
import { useEventCallback } from "@/hooks/useEventCallback";
import { useProviders } from "@/features/runtime/queries";
import {
  channelSummaryByChannel,
  isReadOnlyBotChannel,
  useChannelSummaries,
  useFeishuChannel,
} from "@/features/plugins/channelQuery";
import { usePreferences } from "@/features/settings/Preferences";
import { Composer, type TopicLauncherToggle } from "./Composer";
import {
  ComposerDockBackdrop,
  ComposerDockSlot,
} from "./ComposerDockSlot";
import { isSettledHistoryStatus } from "./composerActions";
import type { OpenChatFile } from "./ChatResponse";
import { ComparisonMessage } from "./ComparisonMessage";
import { ComposerContext } from "./ComposerContext";
import { QueuedMessages } from "./QueuedMessages";
import {
  partitionSessionQueuedRuns,
  withPendingSteers,
} from "./queueModel";
import {
  PendingQuestionPanel,
  selectSessionQuestions,
} from "./PendingQuestionPanel";
import { groupResolvedQuestionsByRun } from "./questionState";
import { runSendKey } from "@/api/sendCache";
import { RunContent } from "./RunContent";
import {
  estimateRunHeight,
  estimateTopicCardHeight,
} from "./estimateRunHeight";
import { findLatestChangeRunId } from "@/features/diff/changeActions";
import { canContinueRun } from "./runControls";
import {
  draftChatId,
  hasConversationDraft,
  readSubmission,
  returnTopicReply,
  transferComposerDraft,
  useDraftScope,
  useComposerDraftActivity,
  useComposerDraftSummary,
} from "./composerDraft";
import { displayChatTitle, formatChannelOrigin } from "./conversationTitle";
import {
  ChatActiveStrip,
  type TopicChatFacetOption,
  type TopicSourceFacetOption,
} from "./ChatActiveStrip";
import { NewChat } from "./NewChat";
import { Topic, topicTitle, type TopicConversationProps } from "./Topic";
import { embeddedTopics, isBackgroundTopic } from "./backgroundTopics";
import type {
  ClearableDelegatedTopic,
  DelegatedTopicMeta,
} from "./delegatedTasksModel";
import {
  EMPTY_TOPIC_FACETS,
  buildActiveChatSummaries,
  buildReverseWaitingMap,
  buildUnifiedSessionSwitchGroups,
  classifyTopicState,
  countTopicFilters,
  extractRelatedReferences,
  hasActiveTopicFacets,
  matchesTopicFacets,
  matchesTopicFilter,
  recentUnclearedTopic,
  resolveDefaultSendChatId,
  summarizeTopicDiff,
  type ActiveChatSummary,
  type TopicFacetFilter,
  type TopicListItemSummary,
  type TopicStatusFilter,
} from "./topicListModel";
import { ChatTopicView } from "./ChatTopicView";
import { ContextResetDivider } from "./ContextResetDivider";
import { SessionWatchBar, useSessionWatches } from "./SessionWatchBar";
import { useRevealEntry } from "./useRevealEntry";
import type { ClipHighlight } from "./conversationFindDom";
import { useUnreadStart } from "./useUnreadStart";
import { useFocusComposer } from "./useFocusComposer";
import { isWorking } from "./RunStatus";
import {
  agentTopicsQuery,
  chatDelegationsQuery,
  chatQuery,
  prefetchTopic,
  seedOrPrefetchInheritedRuns,
  sessionQuery,
  useAgentChatsOverview,
  useAgentLiveRunsMeta,
  useChatActivity,
  type LiveRunMeta,
} from "./queries";
import type { OpenRun } from "./DelegatedTasks";
import {
  ActiveDelegationsBar,
  isDelegatedRunActive,
  selectSessionDelegations,
} from "./ActiveDelegationsBar";
import { BackgroundTasksDock } from "./BackgroundTasksDock";
import { SubagentInspectorShell } from "./SubagentInspector";
import {
  ImagePreview,
  ImagePreviewProvider,
  useImagePreview,
} from "./ImagePreview";
import {
  ConversationNoteLinks,
  useLinkedNotes,
} from "@/features/tasks/ConversationNoteLinks";
import { taskNotesQuery } from "@/features/tasks/noteQueries";
import {
  ConversationFindBar,
  ConversationFindContext,
  useConversationFind,
} from "./ConversationFindBar";
import {
  countLocalRunMatches,
  countLocalTopicCardMatches,
  countTextOccurrences,
  type FindEntryHit,
} from "./conversationFindModel";

type ChatProps = {
  positions: MessagePositions;
  /** Workspace tab ID owning this view (defaults to `chatId` for standalone chat tabs). */
  tabId?: string;
  /** Standalone single-chat mode (detached side-pane or cross-agent chat); hides cross-chat switcher. */
  standalone?: boolean;
  /** Controlled container mode when hosted inside the primary `chats` hub tab. */
  defaultToMain?: boolean;
  chatMode?: ChatHubMode;
  onHubChange?: (patch: ChatHubPatch) => void;
  onDetachChat?: (chatId: string, title: string) => void;
  onPrefetchChat?: (chatId: string) => void;
  onNewChat?: () => void;
  onSearchMessages?: (trigger: HTMLElement | null) => void;
  onDraftSent?: (chatId: string) => void;
  chatId: string;
  agent: Agent;
  onForward: (message: MessageQuote) => void;
  onOpenFile: OpenChatFile;
  onOpenComparisonTopic: (session: Session) => void;
  onOpenRun: OpenRun;
  onOpenAgent: (id: string) => void;
  onOpenAutomation?: (id: string) => void;
  visible: boolean;
  enabled: boolean;
  focusedPane?: boolean;
  findRequest?: { scopeId: string; key: number };
  onFindHandled?: (key: number) => void;
  focus: boolean | number;
  onFocused?: (key?: number) => void;
  lastReadCursor?: number;
  unreadSequence?: number;
  expandedTopicReadCursor?: number;
  expandedTopicUnreadSequence?: number;
  onRead: (sessionId: string, cursor: number) => void;
  expandedTopicId?: string;
  recentTopicIds?: readonly string[];
  onSelectTopic: (
    agentId: string,
    tabId: string,
    sessionId?: string,
    focus?: "composer" | { expand: string },
  ) => void;
  onOpenTopicTool: (
    chatId: string,
    sessionId: string,
    kind: Parameters<TopicConversationProps["onOpenTool"]>[0],
  ) => void;
  openTopics: string[];
  onOpenTopic: (view: SessionView, quote?: MessageQuote) => void;
  pinnedTopicIds: ReadonlySet<string>;
  onPinTopic: (id: string, pinned: boolean) => void;
  readCursors?: Record<string, number>;
  clearedCursors?: Record<string, number>;
  watchedSessionIds?: ReadonlySet<string>;
  openChatTabIds?: ReadonlySet<string>;
  onOpenChat?: (chatId: string, agentId: string, title: string) => void;
  onClearTopic?: (sessionId: string, unreadSequence: number, title: string) => void;
  onRestoreTopic?: (sessionId: string, title: string) => void;
  revealKey?: number;
  revealTopic?: string;
  revealRun?: string;
  revealHighlight?: ClipHighlight;
  revealComparison?: string;
  focusRevealedEntry?: boolean | "expand";
  onRevealed?: (key?: number) => void;
  onLocateTask: (id: string) => void;
  onLocateChannel: (channel: string) => void;
};

const timelineKey = (entry: TimelineEntry) => entry.comparisonId || entry.runId;
const chatTimelineMessageId = (
  item: { rowKind: "context-reset"; reset: ContextReset } | { rowKind: "entry"; entry: TimelineEntry },
) =>
  item.rowKind === "context-reset"
    ? `context-reset:${item.reset.id}`
    : timelineKey(item.entry);
const emptyAgents: Agent[] = [];
const emptyRuns: Run[] = [];
const emptyLiveRunMeta: LiveRunMeta[] = [];
const emptyRequests: Request[] = [];
const emptyRequestIds: ReadonlySet<string> = new Set();
const emptyTabIds: ReadonlySet<string> = new Set();
const emptyCursors: Record<string, number> = {};
const emptyChatsMap = new Map<string, ChatRecord>();
const emptyComparisonsMap = new Map<string, Comparison>();

function isLiveChatEntry(entry: ActiveChatSummary["entry"]) {
  return (
    !entry.quiet &&
    (entry.activeTopicCount > 0 ||
      entry.status !== undefined ||
      entry.unread ||
      Boolean(entry.hasDraft))
  );
}

export const Chat = memo(function Chat(props: ChatProps) {
  const historyId = props.standalone
    ? props.chatId
    : props.chatMode === "draft"
      ? `draft:${props.agent.id}`
      : props.chatMode === "chat"
        ? props.chatId || `all:${props.agent.id}`
        : `all:${props.agent.id}`;
  return (
    <MessageScrollerProvider
      key={historyId}
      historyId={historyId}
      positions={props.positions}
      active={props.enabled}
    >
      <ImagePreviewProvider>
        <ChatContent {...props} />
      </ImagePreviewProvider>
    </MessageScrollerProvider>
  );
});

function ChatContent(props: ChatProps) {
  const {
    tabId,
    defaultToMain,
    standalone = false,
    chatMode,
    onHubChange,
    onDetachChat,
    onPrefetchChat,
    onNewChat,
    onSearchMessages,
    onDraftSent,
    chatId,
    agent,
    onForward,
    onOpenFile,
    onOpenComparisonTopic,
    onOpenRun,
    onOpenAgent,
    onOpenAutomation,
    visible,
    enabled,
    focusedPane,
    findRequest,
    onFindHandled,
    focus,
    onFocused,
    lastReadCursor = 0,
    unreadSequence = 0,
    expandedTopicReadCursor = 0,
    expandedTopicUnreadSequence = 0,
    onRead,
    openTopics,
    onOpenTopic,
    expandedTopicId,
    onSelectTopic,
    onOpenTopicTool,
    pinnedTopicIds,
    onPinTopic,
    readCursors = emptyCursors,
    clearedCursors,
    watchedSessionIds,
    openChatTabIds = emptyTabIds,
    onOpenChat,
    onClearTopic,
    onRestoreTopic,
    revealKey,
    revealTopic,
    revealRun,
    revealHighlight,
    revealComparison,
    focusRevealedEntry,
    onRevealed,
    onLocateTask,
    onLocateChannel,
  } = props;
  const host = useHost();
  const sourceTabId = tabId ?? chatId;
  const draftActive = !standalone && (chatMode === "draft" || !chatId);
  const [writingNewTopic, setWritingNewTopic] = useState(false);
  const [topicFilter, setTopicFilter] = useState<TopicStatusFilter>("all");
  const [topicFacets, setTopicFacets] =
    useState<TopicFacetFilter>(EMPTY_TOPIC_FACETS);
  const [foldCleared, setFoldCleared] = useState(true);
  const [unsupportedAgentId, setUnsupportedAgentId] = useState<string>();
  const [localMode, setLocalMode] = useState<"all" | "chat" | undefined>();
  const [pulsedTopicId, setPulsedTopicId] = useState<string>();
  const effectiveMode = onHubChange ? chatMode : localMode;
  const setMode = useCallback(
    (next: ChatHubMode, nextChatId?: string) => {
      if (onHubChange) {
        onHubChange({
          chatMode: next,
          ...(nextChatId !== undefined ? { chatId: nextChatId } : {}),
        });
      } else if (next === "all" || next === "chat") {
        setLocalMode(next);
      }
    },
    [onHubChange],
  );
  const pulseTimer = useRef<number | undefined>(undefined);
  const pendingRevealTopic = useRef<string | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(pulseTimer.current), []);
  const onExpand = useCallback(
    (id: string) => {
      prefetchTopic(id, chatId, host.client);
      setWritingNewTopic(false);
      onSelectTopic(agent.id, sourceTabId, id);
    },
    [agent.id, chatId, host.client, onSelectTopic, sourceTabId],
  );
  const externalReveal = !!(revealTopic || revealRun || revealComparison);
  const inlineTopic = !externalReveal && !draftActive ? expandedTopicId : undefined;
  useEffect(() => {
    if (externalReveal) {
      if (expandedTopicId) onSelectTopic(agent.id, sourceTabId);
      if (revealComparison || (revealRun && !revealTopic)) {
        setMode("chat", chatId);
      }
    }
  }, [
    externalReveal,
    expandedTopicId,
    onSelectTopic,
    agent.id,
    sourceTabId,
    chatId,
    revealComparison,
    revealRun,
    revealTopic,
    setMode,
  ]);
  const { t } = useTranslation();
  const { preferences } = usePreferences();
  const composer = useContext(ComposerContext);
  const quote = composer?.quote;
  const edit = composer?.edit;
  const quoteMessage = useCallback(
    (message: MessageQuote) => quote?.(chatId, message),
    [chatId, quote],
  );
  const editMessage = useCallback(
    (run: Run) => edit?.(chatId, run),
    [chatId, edit],
  );
  const providers = useProviders();
  const preview = useImagePreview();
  const hasChat = Boolean(chatId) && !draftActive;
  const [anchor, setAnchor] = useState(() => {
    if (!chatId) return undefined;
    const saved = props.positions.get(chatId);
    return isSavedMessagePositionFresh(saved, {
      activitySequence: unreadSequence,
    })
      ? saved?.anchor
      : undefined;
  });
  const { data: agentOverview } = useAgentChatsOverview(agent.id, enabled);
  const aggregateUnsupported = unsupportedAgentId === agent.id;
  const hasAnyAgentSessions = useMemo(
    () => hasAgentSessions(agentOverview?.conversations, agent.id),
    [agentOverview?.conversations, agent.id],
  );
  const canAggregate =
    !standalone && hasAnyAgentSessions && !aggregateUnsupported;
  const wantAggregate =
    !draftActive && canAggregate && effectiveMode === "all";
  const agentTopicsView = useInfiniteQuery({
    ...agentTopicsQuery(agent.id, anchor),
    enabled: enabled && wantAggregate,
    subscribed: enabled && wantAggregate,
    retry: (failureCount, error) =>
      !(error instanceof APIError && error.status === 404) &&
      failureCount < 3,
  });
  const isAggregate404 =
    agentTopicsView.error instanceof APIError &&
    agentTopicsView.error.status === 404;
  useEffect(() => {
    if (isAggregate404) setUnsupportedAgentId(agent.id);
  }, [isAggregate404, agent.id]);
  const aggregateAll = wantAggregate && !isAggregate404;
  const draftScope = useDraftScope();
  const recentTopic = useMemo(
    () =>
      aggregateAll && !inlineTopic
        ? recentUnclearedTopic(
            props.recentTopicIds,
            agentOverview?.conversations,
            clearedCursors,
          )
        : undefined,
    [
      aggregateAll,
      inlineTopic,
      props.recentTopicIds,
      agentOverview?.conversations,
      clearedCursors,
    ],
  );
  useLayoutEffect(() => {
    if (enabled && aggregateAll && inlineTopic && agentOverview) {
      returnTopicReply(draftScope, agent.id, agentOverview.conversations);
    }
  }, [
    enabled,
    aggregateAll,
    inlineTopic,
    draftScope,
    agent.id,
    agentOverview?.conversations,
  ]);
  const needSingleChatData = hasChat && !aggregateAll && !inlineTopic;
  const view = useInfiniteQuery({
    ...chatQuery(chatId, anchor),
    enabled: enabled && needSingleChatData,
    subscribed: enabled && needSingleChatData,
    placeholderData: (prev, prevQuery) =>
      prevQuery?.queryKey[0] === "chat" && prevQuery?.queryKey[1] === chatId
        ? prev
        : undefined,
  });
  const { data: delegations } = useQuery({
    ...chatDelegationsQuery(chatId),
    enabled: enabled && needSingleChatData,
    subscribed: enabled && needSingleChatData,
  });
  const { data: overview } = useChatActivity(
    chatId,
    enabled && !aggregateAll && !inlineTopic,
  );
  const { data: agentLiveRunsMeta } = useAgentLiveRunsMeta(
    agent.id,
    enabled && aggregateAll,
  );
  const agents =
    (aggregateAll || inlineTopic ? agentOverview?.agents : overview?.agents) ??
    agentOverview?.agents ??
    overview?.agents ??
    emptyAgents;
  const hasOverview =
    aggregateAll || Boolean(inlineTopic)
      ? Boolean(agentOverview)
      : Boolean(overview);
  const draftActivity = useComposerDraftActivity(enabled);
  const scroller = useMessageScroller();
  const chatViewData = useMemo(() => {
    const pages = [...(view.data?.pages ?? [])].reverse();
    const entries = pages.flatMap((page) => page.entries);
    return {
      entries,
      sessions: new Map(
        pages.flatMap((page) => page.sessions.map((s) => [s.id, s])),
      ),
      runs: new Map(
        pages.flatMap((page) => page.runs.map((run) => [run.id, run])),
      ),
      comparisons: new Map(
        pages.flatMap((page) =>
          (page.comparisons ?? []).map((item) => [item.id, item]),
        ),
      ),
      topicPreviews: new Map(
        pages.flatMap((page) => Object.entries(page.topicPreviews ?? {})),
      ),
      hasMainMessages: entries.some((entry) => entry.kind === "main"),
    };
  }, [view.data?.pages]);
  const latestPage = view.data?.pages[0];
  const lastChatRef = useRef(latestPage?.chat);
  if (latestPage?.chat) lastChatRef.current = latestPage.chat;
  const overviewChat = useMemo(
    () => agentOverview?.chats.find((chat) => chat.id === chatId),
    [agentOverview?.chats, chatId],
  );
  const chatMeta =
    latestPage?.chat ??
    overviewChat ??
    (lastChatRef.current?.id === chatId ? lastChatRef.current : undefined);
  const channel = chatMeta?.channel;
  const { data: channelSummaries } = useChannelSummaries(visible && Boolean(channel));
  const botChat = isReadOnlyBotChannel(channel, channelSummaries);
  const isFeishuBot = channel === "feishu";
  const channelSummary = channelSummaryByChannel(channel, channelSummaries);
  const isCanonicalMainChat =
    !chatMeta ||
    ((!chatMeta.source || chatMeta.source === "user") &&
      !chatMeta.channel &&
      !chatMeta.taskId &&
      !chatMeta.noteId &&
      !chatMeta.taskSourceId &&
      !chatMeta.sharedScope);
  const singleMainChat = Boolean(
    defaultToMain && !standalone && !draftActive && isCanonicalMainChat,
  );
  // Only the switcher consumes the directory, its counters and sorted groups.
  const showSwitcher =
    !inlineTopic && (draftActive ? !defaultToMain : !singleMainChat);
  const chatHistoryOverview = showSwitcher ? agentOverview : undefined;
  const stripCurrentChatId =
    !standalone && (effectiveMode === "all" || draftActive) ? "" : chatId;
  const chatHistoryEntries = useMemo(() => {
    if (!chatHistoryOverview) return undefined;
    return buildChatHistory({
      agentId: agent.id,
      overview: chatHistoryOverview,
      readCursors,
      clearedCursors,
      draftActivity,
      openTabIds: openChatTabIds,
      activeTabId: stripCurrentChatId,
      titleOf: (chat) => displayChatTitle(chat, t),
      sourceLabelOf: (badge) => chatSourceBadgeLabel(badge, t),
    }).entries;
  }, [
    agent.id,
    chatHistoryOverview,
    clearedCursors,
    draftActivity,
    openChatTabIds,
    readCursors,
    stripCurrentChatId,
    t,
  ]);
  const activeChats = useMemo(
    () =>
      buildActiveChatSummaries({
        agentId: agent.id,
        currentChatId: stripCurrentChatId,
        overview: chatHistoryOverview,
        readCursors,
        clearedCursors,
        draftActivity,
        openTabIds: openChatTabIds,
        titleOf: (chat) => displayChatTitle(chat, t),
        sourceLabelOf: (badge) => chatSourceBadgeLabel(badge, t),
        precomputedEntries: chatHistoryEntries,
      }),
    [
      agent.id,
      chatHistoryEntries,
      chatHistoryOverview,
      stripCurrentChatId,
      clearedCursors,
      draftActivity,
      openChatTabIds,
      readCursors,
      t,
    ],
  );
  const nonQuietChatCount = useMemo(
    () =>
      chatHistoryEntries
        ? chatHistoryEntries.filter((entry) => !entry.quiet).length
        : 0,
    [chatHistoryEntries],
  );
  const switchGroups = useMemo(
    () =>
      buildUnifiedSessionSwitchGroups({
        agentId: agent.id,
        currentChatId: stripCurrentChatId,
        overview: chatHistoryOverview,
        pinnedIds: pinnedTopicIds,
        readCursors,
        clearedCursors,
        draftActivity,
        openTabIds: openChatTabIds,
        titleOf: (chat) => displayChatTitle(chat, t),
        sourceLabelOf: (badge) => chatSourceBadgeLabel(badge, t),
        precomputedEntries: chatHistoryEntries,
      }),
    [
      agent.id,
      chatHistoryEntries,
      chatHistoryOverview,
      clearedCursors,
      draftActivity,
      openChatTabIds,
      pinnedTopicIds,
      readCursors,
      stripCurrentChatId,
      t,
    ],
  );
  const temporaryChatId = useMemo(() => {
    if (
      standalone ||
      draftActive ||
      aggregateAll ||
      !chatId ||
      nonQuietChatCount <= 1
    ) {
      return undefined;
    }
    const current = activeChats.find(({ entry }) => entry.chat.id === chatId);
    if (!current) return undefined;
    return !isLiveChatEntry(current.entry) && !openChatTabIds.has(chatId)
      ? chatId
      : undefined;
  }, [
    activeChats,
    aggregateAll,
    chatId,
    draftActive,
    nonQuietChatCount,
    openChatTabIds,
    standalone,
  ]);
  const sendChatId = useMemo(
    () =>
      aggregateAll && !inlineTopic
        ? resolveDefaultSendChatId(
            agentOverview?.chats ?? [],
            agent.id,
            chatId,
            agentOverview?.conversations,
          )
        : chatId,
    [
      agent.id,
      agentOverview?.chats,
      agentOverview?.conversations,
      aggregateAll,
      chatId,
      inlineTopic,
    ],
  );
  const agentTopicsData = useMemo(() => {
    if (!aggregateAll) return undefined;
    const pages = [...(agentTopicsView.data?.pages ?? [])].reverse();
    const outgoing: Record<string, DelegatedRun[]> = {};
    const sources: Record<string, DelegationTarget> = {};
    const chatsById = new Map<string, ChatRecord>();
    for (const chat of agentOverview?.chats ?? []) {
      chatsById.set(chat.id, chat);
    }
    for (const page of pages) {
      for (const chat of page.chats ?? []) {
        chatsById.set(chat.id, chat);
      }
      if (page.delegations?.outgoing) {
        Object.assign(outgoing, page.delegations.outgoing);
      }
      if (page.delegations?.sources) {
        Object.assign(sources, page.delegations.sources);
      }
    }
    const mergedDelegations: ChatDelegations = { outgoing, sources };
    const sessions = new Map<string, Session>();
    for (const page of pages) {
      for (const s of page.sessions) {
        const cardChat = s.kind === "main" ? chatsById.get(s.chatId) : undefined;
        sessions.set(
          s.id,
          cardChat
            ? {
                ...s,
                title: s.title || displayChatTitle(cardChat, t),
                taskId: s.taskId || cardChat.taskId,
              }
            : s,
        );
      }
    }
    return {
      entries: pages.flatMap((page) => page.entries),
      sessions,
      runs: new Map(
        pages.flatMap((page) => page.runs.map((run) => [run.id, run])),
      ),
      comparisons: new Map(
        pages.flatMap((page) =>
          (page.comparisons ?? []).map((item) => [item.id, item]),
        ),
      ),
      topicPreviews: new Map(
        pages.flatMap((page) => Object.entries(page.topicPreviews ?? {})),
      ),
      delegations: mergedDelegations,
      chatsById,
    };
  }, [aggregateAll, agentTopicsView.data?.pages, agentOverview?.chats, t]);
  const activeView = aggregateAll ? agentTopicsView : view;
  const activeLatestPage = aggregateAll
    ? agentTopicsView.data?.pages[0]
    : latestPage;
  const entries = agentTopicsData?.entries ?? chatViewData.entries;
  const sessions = agentTopicsData?.sessions ?? chatViewData.sessions;
  const runs = agentTopicsData?.runs ?? chatViewData.runs;
  const comparisons = aggregateAll
    ? (agentTopicsData?.comparisons ?? emptyComparisonsMap)
    : chatViewData.comparisons;
  const topicPreviews =
    agentTopicsData?.topicPreviews ?? chatViewData.topicPreviews;
  const activeDelegations = aggregateAll
    ? agentTopicsData?.delegations
    : delegations;
  const chatsById = agentTopicsData?.chatsById ?? emptyChatsMap;
  const hasMainMessages = chatViewData.hasMainMessages;
  const chatLiveRuns = useMemo(
    () => new Map(overview?.runs.map((run) => [run.id, run])),
    [overview?.runs],
  );
  const activeLiveRunsMetaList = aggregateAll
    ? (agentLiveRunsMeta ?? emptyLiveRunMeta)
    : (overview?.runMeta ?? emptyLiveRunMeta);
  const activeRunsBySession = useMemo(() => {
    const map = new Map<string, Run[]>();
    if (!aggregateAll) {
      for (const run of overview?.runs ?? emptyRuns) {
        const list = map.get(run.sessionId);
        if (list) list.push(run);
        else map.set(run.sessionId, [run]);
      }
    }
    return map;
  }, [aggregateAll, overview?.runs]);
  const liveSessionIds = useMemo(() => {
    const set = new Set<string>();
    for (const run of activeLiveRunsMetaList) {
      set.add(run.sessionId);
    }
    return set;
  }, [activeLiveRunsMetaList]);
  const activeRequestsList = aggregateAll
    ? (agentOverview?.requests ?? overview?.requests ?? emptyRequests)
    : (overview?.requests ?? emptyRequests);
  const liveRuns = useMemo(
    () => (aggregateAll ? undefined : chatLiveRuns),
    [aggregateAll, chatLiveRuns],
  );
  const selectAggregate = useCallback(() => {
    setMode("all");
    setAnchor(undefined);
    requestAnimationFrame(() => scroller.current?.scrollToEnd());
  }, [scroller, setMode]);
  const selectSpecificChat = useCallback(
    (targetChatId: string, title: string) => {
      if (onHubChange) {
        onHubChange({
          chatMode: "chat",
          chatId: targetChatId,
          expandedTopicId: undefined,
        });
        if (targetChatId === chatId) {
          setAnchor(undefined);
          requestAnimationFrame(() => scroller.current?.scrollToEnd());
        }
        return;
      }
      setMode("chat");
      if (targetChatId === chatId) {
        setAnchor(undefined);
        requestAnimationFrame(() => scroller.current?.scrollToEnd());
      } else {
        onOpenChat?.(targetChatId, agent.id, title);
      }
    },
    [agent.id, chatId, onHubChange, onOpenChat, scroller, setMode],
  );
  const cancelDraft = useCallback(() => {
    if (!onHubChange) return;
    if (chatId) {
      onHubChange({ chatMode: undefined });
    } else if (activeChats[0]) {
      onHubChange({
        chatMode: undefined,
        chatId: activeChats[0].entry.chat.id,
      });
    }
  }, [activeChats, chatId, onHubChange]);
  const { data: feishu } = useFeishuChannel(
    visible && isFeishuBot && !draftActive && !aggregateAll,
  );
  const activeFeishuBot = feishu?.bots?.find((b) => b.chatId === chatId);
  const feishuActiveHere = isFeishuBot
    ? feishu
      ? activeFeishuBot
        ? feishu.enabled && activeFeishuBot.enabled
        : feishu.chatId === chatId && feishu.enabled && !feishu.paused
      : false
    : botChat && (channelSummary?.enabled ?? true);
  const feishuHistoryChat = isFeishuBot
    ? feishu
      ? feishu.bots?.length
        ? !activeFeishuBot && feishu.bots.every((b) => !b.enabled)
        : feishu.chatId !== chatId
      : false
    : botChat && channelSummary !== undefined && !channelSummary.enabled;
  const stop = useMutation({
    mutationFn: (runId: string) => host.api(`/runs/${runId}/stop`, {}),
    onError: (error) => toast.error(error.message),
  });
  const sourceTopic = useMutation({
    mutationFn: ({
      runId,
      sourceTopicId,
    }: Pick<TimelineEntry, "runId" | "sourceTopicId">) =>
      sourceTopicId
        ? host.client.fetchQuery(sessionQuery(sourceTopicId))
        : host.api<SessionView>(`/chats/${chatId}/topics`, { sourceRunId: runId }),
    onSuccess: (topic, { sourceTopicId }) => {
      if (!sourceTopicId) {
        void host.client.invalidateQueries({ queryKey: ["chat", chatId] });
        void host.client.invalidateQueries({ queryKey: ["overview"] });
      }
      onOpenTopic(topic);
    },
    onError: (error) => toast.error(error.message),
  });
  const forkFromRun = useMutation({
    mutationFn: ({
      sessionId,
      runId,
    }: {
      sessionId: string;
      runId: string;
    }) =>
      host.api<SessionView>(`/sessions/${encodeURIComponent(sessionId)}/fork`, {
        upToRunId: runId,
      }),
    onSuccess: (topic, { sessionId, runId }) => {
      let candidates: Run[] | undefined;
      const target = runs.get(runId);
      if (!activeView.hasNextPage && target) {
        candidates = [...runs.values()]
          .filter(
            (item) =>
              item.sessionId === sessionId &&
              !item.superseded &&
              isSettledHistoryStatus(item.status) &&
              item.sequence <= target.sequence,
          )
          .sort((a, b) => a.sequence - b.sequence);
      }
      seedOrPrefetchInheritedRuns(host.client, topic, candidates);
      void host.client.invalidateQueries({ queryKey: ["chat", chatId] });
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      onOpenTopic(topic);
    },
    onError: (error) => toast.error(error.message),
  });
  const handleForkRun = useEventCallback((sessionId: string, runId: string) => {
    forkFromRun.mutate({ sessionId, runId });
  });
  const main = latestPage?.sessions.find((session) => session.kind === "main");
  const linkedNotes = useLinkedNotes(main?.id, enabled && !aggregateAll);
  const mainWatches = useSessionWatches(
    main?.id ?? "",
    enabled && !aggregateAll && !inlineTopic,
  );
  const hasTopics = useMemo(
    () =>
      entries.some(
        (entry) =>
          !entry.comparisonId &&
          (entry.kind === "topic" || (aggregateAll && entry.kind === "main")),
      ),
    [aggregateAll, entries],
  );
  const allNotesQuery = useQuery({
    ...taskNotesQuery,
    enabled: enabled && hasTopics && !inlineTopic,
    subscribed: enabled && hasTopics && !inlineTopic,
    retry: false,
  });
  const notesBySession = useMemo(() => {
    const map = new Map<string, TaskNoteSummary[]>();
    for (const note of allNotesQuery.data ?? []) {
      if (note.state === "deleted" || !note.sessionLinks?.length) continue;
      for (const sid of note.sessionLinks) {
        const list = map.get(sid);
        if (list) list.push(note);
        else map.set(sid, [note]);
      }
    }
    return map;
  }, [allNotesQuery.data]);
  const {
    topicSummaries,
    facetMatches,
    topicFilterCounts,
    sourceFacetOptions,
    chatFacetOptions,
    pinnedFacetCount,
    localOnlyFacetCount,
  } = useMemo(() => {
    const convById = new Map(
      hasTopics
        ? agentOverview?.conversations.map((conv) => [conv.id, conv] as const)
        : undefined,
    );
    const liveRunsBySession = new Map<string, LiveRunMeta[]>();
    const liveMetaById = new Map<string, LiveRunMeta>();
    for (const run of activeLiveRunsMetaList) {
      liveMetaById.set(run.id, run);
      const list = liveRunsBySession.get(run.sessionId);
      if (list) list.push(run);
      else liveRunsBySession.set(run.sessionId, [run]);
    }
    const pendingBySession = new Map<string, number>();
    for (const req of activeRequestsList) {
      pendingBySession.set(
        req.sessionId,
        (pendingBySession.get(req.sessionId) ?? 0) + 1,
      );
    }

    type Prepared = {
      session: Session;
      root: LiveRunMeta;
      latest: LiveRunMeta;
      title: string;
      sessionRuns: LiveRunMeta[];
      pinned: boolean;
      sourceGroup: ChatSourceGroup;
      sourceChat?: ChatRecord;
      localOnly: boolean;
      state: ReturnType<typeof classifyTopicState>;
      diff: ReturnType<typeof summarizeTopicDiff>;
    };
    const prepared: Prepared[] = [];
    const sourceCounts = new Map<ChatSourceGroup, number>();
    const chatCounts = new Map<string, TopicChatFacetOption>();
    let pinnedCount = 0;
    let localOnlyCount = 0;

    for (const entry of entries) {
      if (
        entry.comparisonId ||
        (entry.kind !== "topic" && !(aggregateAll && entry.kind === "main"))
      ) {
        continue;
      }
      const liveRoot = liveMetaById.get(entry.runId);
      const pageRoot = runs.get(entry.runId);
      const root =
        liveRoot &&
        pageRoot &&
        !active(pageRoot.status) &&
        !["queued", "paused", "steering"].includes(pageRoot.status) &&
        (active(liveRoot.status) ||
          ["queued", "paused", "steering"].includes(liveRoot.status))
          ? pageRoot
          : (liveRoot ?? pageRoot);
      const session = sessions.get(entry.sessionId);
      if (!root || !session) continue;
      const sessionLive = liveRunsBySession.get(session.id) ?? emptyLiveRunMeta;
      const previewList = topicPreviews.get(session.id) ?? emptyRuns;
      const bySeq = new Map<number, LiveRunMeta>();
      if (!root.superseded) bySeq.set(root.sequence, root);
      for (const r of previewList) bySeq.set(r.sequence, r);
      for (const r of sessionLive) bySeq.set(r.sequence, r);
      const sessionRuns = [...bySeq.values()].sort(
        (a, b) => a.sequence - b.sequence,
      );
      const latest = sessionRuns.at(-1) ?? root;
      const conversation = convById.get(session.id);
      const isPinned =
        pinnedTopicIds.has(session.id) || (conversation?.pinnedAt ?? 0) > 0;
      const state = classifyTopicState({
        sessionId: session.id,
        conversation,
        latestStatus: latest.status,
        liveRuns: sessionLive,
        pendingCount: pendingBySession.get(session.id) ?? 0,
        pinned: isPinned,
        hasDraft: hasConversationDraft(draftActivity, {
          id: session.id,
          chatId: session.chatId,
          kind: session.kind,
        }),
        hasActiveWatch: Boolean(watchedSessionIds?.has(session.id)),
        delegationSettings: agentOverview?.delegationSettings,
        readCursors,
        clearedCursors,
      });
      const sourceChat = aggregateAll
        ? chatsById.get(session.chatId)
        : chatMeta;
      const classified = classifySessionSource(session, sourceChat);
      const localOnly = Boolean(sourceChat?.localOnly);
      sourceCounts.set(
        classified.group,
        (sourceCounts.get(classified.group) ?? 0) + 1,
      );
      if (isPinned) pinnedCount += 1;
      if (localOnly) localOnlyCount += 1;
      if (aggregateAll) {
        const existingChatOpt = chatCounts.get(session.chatId);
        if (existingChatOpt) {
          existingChatOpt.count += 1;
        } else {
          chatCounts.set(session.chatId, {
            id: session.chatId,
            title: sourceChat
              ? displayChatTitle(sourceChat, t)
              : t("workspace.chat"),
            badge: classified.badge,
            count: 1,
          });
        }
      }
      const fallbackMainTitle =
        session.kind === "main" && sourceChat?.titleIsCustom
          ? sourceChat.title
          : undefined;
      prepared.push({
        session,
        root,
        latest,
        title:
          fallbackMainTitle || topicTitle(session, root) || t("chat.topic"),
        sessionRuns,
        pinned: isPinned,
        sourceGroup: classified.group,
        sourceChat,
        localOnly,
        state,
        diff: summarizeTopicDiff(sessionRuns),
      });
    }

    const reverseWaiting = buildReverseWaitingMap(
      prepared.map((item) => ({
        sessionId: item.session.id,
        runId: item.root.id,
        title: item.title,
        status: item.latest.status,
        waitingOn: item.latest.waitingOn,
      })),
    );

    const summaries = new Map<string, TopicListItemSummary>();
    const facetMatches = new Set<string>();
    const facetMatchedStates: ReturnType<typeof classifyTopicState>[] = [];
    for (const item of prepared) {
      const hf = item.session.handoffFrom;
      const handoff = hf
        ? {
            sessionId: hf.sessionId,
            runId: hf.upToRunId,
            kind: hf.kind,
            title:
              hf.kind === "topic"
                ? convById.get(hf.sessionId)?.title ||
                  sessions.get(hf.sessionId)?.title
                : undefined,
            sameChat:
              sessions.has(hf.sessionId) ||
              convById.get(hf.sessionId)?.chatId === chatId,
          }
        : undefined;
      const classified = classifySessionSource(item.session, item.sourceChat);
      const showChatSource =
        classified.group !== "user" ||
        classified.badge !== "user" ||
        (aggregateAll && item.localOnly);
      const chatSourceTitle = item.session.channel
        ? formatChannelOrigin(item.session.channel, t) ||
          chatSourceBadgeLabel(classified.badge, t)
        : item.sourceChat &&
            item.sourceChat.source &&
            item.sourceChat.source !== "user"
          ? displayChatTitle(item.sourceChat, t)
          : chatSourceBadgeLabel(classified.badge, t);
      const chatSource = showChatSource
        ? {
            id: item.session.chatId,
            title: chatSourceTitle,
            group: classified.group,
            badge: classified.badge,
            localOnly: item.localOnly,
            isCurrent: item.session.chatId === chatId,
            sessionKind: (item.session.kind === "main" ? "main" : "topic") as
              | "main"
              | "topic",
          }
        : undefined;
      summaries.set(item.session.id, {
        ...item.state,
        diff: item.diff,
        chatSource,
        handoff,
        blocks: reverseWaiting.get(item.session.id) ?? [],
        outgoingDelegations: selectSessionDelegations(
          activeDelegations,
          item.session.id,
          item.sessionRuns,
        ),
        relatedRefs: extractRelatedReferences(
          item.sessionRuns
            .filter((run) => run.id !== item.root.id)
            .flatMap((run) => run.references ?? []),
          item.root.references,
        ),
        linkedNotes: notesBySession.get(item.session.id) ?? [],
      });
      if (
        matchesTopicFacets(
          {
            sourceGroup: item.sourceGroup,
            pinned: item.pinned,
            localOnly: item.localOnly,
            chatId: item.session.chatId,
          },
          topicFacets,
        )
      ) {
        facetMatches.add(item.session.id);
        facetMatchedStates.push(item.state);
      }
    }
    const sourceOrder: readonly ChatSourceGroup[] = [
      "user",
      "channel",
      "automation",
      "task",
      "delegation",
    ];
    const sourceOptions: TopicSourceFacetOption[] = [];
    for (const id of sourceOrder) {
      const count = sourceCounts.get(id) ?? 0;
      if (count > 0) sourceOptions.push({ id, count });
    }
    const chatOptions = [...chatCounts.values()].sort(
      (a, b) => b.count - a.count,
    );
    return {
      topicSummaries: summaries,
      facetMatches,
      topicFilterCounts: countTopicFilters(facetMatchedStates),
      sourceFacetOptions: sourceOptions,
      chatFacetOptions: chatOptions,
      pinnedFacetCount: pinnedCount,
      localOnlyFacetCount: localOnlyCount,
    };
  }, [
    activeDelegations,
    activeLiveRunsMetaList,
    activeRequestsList,
    agentOverview?.conversations,
    agentOverview?.delegationSettings,
    aggregateAll,
    chatId,
    chatMeta,
    chatsById,
    clearedCursors,
    draftActivity,
    entries,
    hasTopics,
    notesBySession,
    pinnedTopicIds,
    readCursors,
    runs,
    sessions,
    t,
    topicFacets,
    topicPreviews,
    watchedSessionIds,
  ]);
  const facetsActive = hasActiveTopicFacets(topicFacets);
  const foldClearedCards = topicFilter === "all" && foldCleared;
  const visibleEntries = useMemo(() => {
    if (topicFilter === "all" && !facetsActive) return entries;
    return entries.filter((entry) => {
      if (
        entry.comparisonId ||
        (entry.kind !== "topic" && !(aggregateAll && entry.kind === "main"))
      ) {
        return false;
      }
      const summary = topicSummaries.get(entry.sessionId);
      if (!summary || !matchesTopicFilter(summary, topicFilter)) return false;
      return !facetsActive || facetMatches.has(entry.sessionId);
    });
  }, [
    aggregateAll,
    entries,
    facetMatches,
    facetsActive,
    topicFilter,
    topicSummaries,
  ]);
  const embedded = useMemo(
    () =>
      embeddedTopics(
        visibleEntries,
        sessions,
        runs,
        aggregateAll ? undefined : delegations,
      ),
    [visibleEntries, sessions, runs, aggregateAll, delegations],
  );
  const readCursor = view.isPlaceholderData || view.hasPreviousPage ? undefined : latestPage?.cursor;
  const panel = useRef<HTMLDivElement>(null);
  const [sendSyncSeq, setSendSyncSeq] = useState(0);
  const draftKeyOverride = aggregateAll ? draftChatId(agent.id) : undefined;
  const submission = readSubmission(
    draftScope + (draftKeyOverride ?? sendChatId),
  );
  // The event stream can put a topic on screen before POST /messages returns.
  // Measure the cleared editor in that same commit, using exact send identity.
  const renderedTopicCommandId =
    submission &&
    "operation" in submission &&
    submission.operation === "topic" &&
    submission.commandId &&
    !submission.editRunId &&
    !submission.replaceRunId &&
    visibleEntries.some(
      (entry) =>
        entry.kind === "topic" &&
        runs.get(entry.runId)?.commandId === submission.commandId,
    )
      ? submission.commandId
      : undefined;
  const [composerDockRef, composerDockHeight] =
    useFloatingDockHeight<HTMLDivElement>(
      undefined,
      renderedTopicCommandId ?? sendSyncSeq,
      "chat",
      !activeView.data,
    );
  useConversationContentReady(
    panel,
    enabled &&
      !inlineTopic &&
      (draftActive ||
        Boolean(hasOverview && (activeView.data || activeView.error))),
  );
  const pendingComposerFocus = useRef(false);
  const focusActiveComposerNow = useCallback(() => {
    const editor = panel.current?.querySelector<HTMLElement>(
      ":scope > .chat-composer-wrap .prompt-editor, :scope.chat-topic-view .prompt-editor",
    );
    if (!editor) return false;
    if (document.activeElement !== editor) {
      editor.focus({ preventScroll: true });
    }
    return true;
  }, []);
  const onSent = useEventCallback(
    (result: Run | Comparison, launchedFromTopicId?: string) => {
      const isTopicRun = "operation" in result && result.operation === "topic";
      if (!launchedFromTopicId) {
        if (!inlineTopic) {
          if (!isTopicRun && main && !aggregateAll) {
            const ack = Math.max(readCursor ?? 0, unreadSequence);
            if (ack > 0) onRead(main.id, ack);
          }
          if (
            topicFilter === "cleared" ||
            (topicFilter !== "all" && !isTopicRun && !aggregateAll)
          ) {
            setTopicFilter("all");
          }
          if (anchor) {
            const targetKey = aggregateAll
              ? agentTopicsQuery(agent.id).queryKey
              : chatQuery(chatId).queryKey;
            const anchoredData = activeView.isPlaceholderData ? undefined : activeView.data;
            if (
              anchoredData?.pages?.length &&
              !anchoredData.pages[0]?.nextAfter &&
              !host.client.getQueryData(targetKey)
            ) {
              host.client.setQueryData(targetKey, anchoredData);
              host.client
                .getQueryCache()
                .find({ queryKey: targetKey, exact: true })
                ?.setState({ isInvalidated: true });
            }
          }
          setAnchor(undefined);
          setSendSyncSeq((seq) => seq + 1);
        }
        return;
      }
      if (!isTopicRun) return;
      const root = panel.current;
      const wasInPane = Boolean(
        root &&
          (document.activeElement === document.body ||
            root.contains(document.activeElement)),
      );
      if (
        preferences.openNewTopicOnCreate &&
        enabled &&
        inlineTopic === launchedFromTopicId &&
        wasInPane
      ) {
        onExpand(result.sessionId);
      } else {
        if (inlineTopic === launchedFromTopicId) {
          if (wasInPane) pendingComposerFocus.current = true;
          setWritingNewTopic(false);
        }
        toast.success(t("chat.topicCreated"));
      }
    },
  );
  // In a single Chat every main turn has the same session ID. Matching it
  // would jump the companion pane to the first row of an arbitrary page.
  // Only the aggregate list has a card for the main session itself.
  const topicToReveal =
    !aggregateAll && revealTopic === main?.id ? undefined : revealTopic;
  const mainRuns = useMemo(
    () =>
      chatViewData.entries
        .filter((entry) => entry.kind === "main")
        .map((entry) =>
          pickFresherRun(
            chatLiveRuns.get(entry.runId),
            chatViewData.runs.get(entry.runId),
          ),
        )
        .filter((run): run is Run => !!run),
    [chatViewData.entries, chatViewData.runs, chatLiveRuns],
  );
  const effectiveReadCursor = resolveVisibleReadCursor({
    pageCursor: readCursor,
    conversationUnreadSequence: unreadSequence,
    latestRun: view.isPlaceholderData || view.hasPreviousPage ? undefined : mainRuns.at(-1),
  });
  const acknowledgeMain = useCallback(() => {
    if (main && effectiveReadCursor !== undefined) {
      onRead(main.id, Math.min(unreadSequence, effectiveReadCursor));
    }
  }, [main?.id, effectiveReadCursor, unreadSequence, onRead]);
  const composerHasActiveMainDelegations = useMemo(
    () =>
      selectSessionDelegations(delegations, main?.id, mainRuns).some((d) =>
        isDelegatedRunActive(d.status),
      ),
    [delegations, main?.id, mainRuns],
  );
  const requestsByRun = useMemo(() => {
    const map = new Map<string, Request[]>();
    for (const request of overview?.requests ?? emptyRequests) {
      const list = map.get(request.runId);
      if (list) list.push(request);
      else map.set(request.runId, [request]);
    }
    return map;
  }, [overview?.requests]);
  const prevResolvedQuestionsRef = useRef<{
    requests: readonly (readonly Request[] | undefined)[];
    map: Map<string, Request[]>;
  } | null>(null);
  const resolvedQuestionsByRun = useMemo(() => {
    const pages = view.data?.pages;
    const prev = prevResolvedQuestionsRef.current;
    if (
      prev &&
      pages &&
      prev.requests.length === pages.length &&
      pages.every((page, idx) => page.requests === prev.requests[idx])
    ) {
      return prev.map;
    }
    const map = groupResolvedQuestionsByRun(pages);
    prevResolvedQuestionsRef.current = {
      requests: pages ? pages.map((p) => p.requests) : [],
      map,
    };
    return map;
  }, [view.data?.pages]);
  const prevResolvedApprovalsRef = useRef<{
    requests: readonly (readonly Request[] | undefined)[];
    map: Map<string, Request[]>;
  } | null>(null);
  const resolvedApprovalsByRun = useMemo(() => {
    if (!host.isRemote) return undefined;
    const pages = view.data?.pages;
    const prev = prevResolvedApprovalsRef.current;
    if (
      prev &&
      pages &&
      prev.requests.length === pages.length &&
      pages.every((page, idx) => page.requests === prev.requests[idx])
    ) {
      return prev.map;
    }
    const map = new Map<string, Request[]>();
    const seen = new Set<string>();
    for (const page of pages ?? []) {
      for (const req of page.requests ?? []) {
        if (
          req.kind !== "approval" ||
          req.status === "pending" ||
          seen.has(req.id)
        )
          continue;
        seen.add(req.id);
        const list = map.get(req.runId);
        if (list) list.push(req);
        else map.set(req.runId, [req]);
      }
    }
    prevResolvedApprovalsRef.current = {
      requests: pages ? pages.map((p) => p.requests) : [],
      map,
    };
    return map;
  }, [host.isRemote, view.data?.pages]);
  const mainQuestions = useMemo(
    () => selectSessionQuestions(overview?.requests, main?.id, mainRuns),
    [overview?.requests, main?.id, mainRuns],
  );
  const prevDockedMainIdsRef = useRef<ReadonlySet<string>>(emptyRequestIds);
  const dockedMainQuestionIds = useMemo(() => {
    if (inlineTopic) return undefined;
    if (!mainQuestions.length) {
      prevDockedMainIdsRef.current = emptyRequestIds;
      return emptyRequestIds;
    }
    const prev = prevDockedMainIdsRef.current;
    if (
      prev.size === mainQuestions.length &&
      mainQuestions.every((request) => prev.has(request.id))
    ) {
      return prev;
    }
    const next = new Set(mainQuestions.map((request) => request.id));
    prevDockedMainIdsRef.current = next;
    return next;
  }, [inlineTopic, mainQuestions]);
  const findScope = useMemo(
    () => ({ kind: "chat" as const, chatId }),
    [chatId],
  );
  const loadedOrder = useMemo(() => entries.map(timelineKey), [entries]);
  const computeLocalHits = useCallback(
    (q: string): FindEntryHit[] => {
      const out: FindEntryHit[] = [];
      for (const entry of entries) {
        if (entry.comparisonId) {
          const comparison = comparisons.get(entry.comparisonId);
          if (!comparison) continue;
          const count = countTextOccurrences(comparison.message.input, q);
          if (count > 0) out.push({ entryId: comparison.id, count });
          continue;
        }
        const run = pickFresherRun(
          liveRuns?.get(entry.runId),
          runs.get(entry.runId),
        );
        if (!run) continue;
        if (entry.kind === "topic" || (aggregateAll && entry.kind === "main")) {
          const count = countLocalTopicCardMatches(
            run,
            topicPreviews.get(entry.sessionId) ?? [],
            entry.replyCount,
            q,
          );
          if (count > 0) out.push({ entryId: entry.runId, count });
        } else {
          const count = countLocalRunMatches(run, q);
          if (count > 0) out.push({ entryId: entry.runId, count });
        }
      }
      return out;
    },
    [aggregateAll, entries, comparisons, liveRuns, runs, topicPreviews],
  );
  const chatFindKey =
    !inlineTopic &&
    !draftActive &&
    (findRequest?.scopeId === `chat:${sourceTabId}` ||
      findRequest?.scopeId === `chat:${chatId}`)
      ? findRequest.key
      : 0;
  const handleFindNeedAnchor = useCallback(
    (nextAnchor: string) => {
      if (aggregateAll) {
        setMode("chat", chatId);
      }
      setAnchor(nextAnchor);
    },
    [aggregateAll, chatId, setMode],
  );
  const find = useConversationFind({
    scope: findScope,
    active: enabled && visible && !inlineTopic && !draftActive && !preview.file,
    focused: focusedPane ?? (enabled && visible),
    findRequestKey: chatFindKey,
    onFindHandled,
    loadedOrder,
    computeLocalHits,
    hasNewer: Boolean(activeView.hasPreviousPage),
    onNeedAnchor: handleFindNeedAnchor,
  });
  useFocusComposer(
    panel,
    !inlineTopic && !find.open && !!activeLatestPage ? focus : false,
    onFocused,
  );
  const activeMainRun = (overview?.runs ?? emptyRuns).find(
    (r) => r.sessionId === main?.id && active(r.status),
  );
  const { queuedRuns, pendingSteerRuns } = useMemo(() => {
    const result = partitionSessionQueuedRuns(
      overview?.runs,
      main?.id,
      activeMainRun,
    );
    return {
      queuedRuns: result.queuedRuns.length ? result.queuedRuns : emptyRuns,
      pendingSteerRuns: result.pendingSteerRuns.length
        ? result.pendingSteerRuns
        : emptyRuns,
    };
  }, [overview?.runs, main?.id, activeMainRun]);
  useEffect(() => {
    if (find.open || externalReveal) {
      if (topicFilter !== "all") setTopicFilter("all");
      if (facetsActive) setTopicFacets(EMPTY_TOPIC_FACETS);
    }
  }, [externalReveal, facetsActive, find.open, topicFilter]);

  useEffect(() => {
    setTopicFacets(EMPTY_TOPIC_FACETS);
  }, [agent.id, aggregateAll]);

  const toggleChatFacet = useCallback((targetChatId: string) => {
    setTopicFacets((prev) => ({
      ...prev,
      chatId: prev.chatId === targetChatId ? undefined : targetChatId,
    }));
  }, []);

  const pulseTopic = useCallback((sessionId: string) => {
    setPulsedTopicId(sessionId);
    window.clearTimeout(pulseTimer.current);
    pulseTimer.current = window.setTimeout(() => {
      setPulsedTopicId((cur) => (cur === sessionId ? undefined : cur));
    }, 1050);
  }, []);

  const revealLocalTopic = useEventCallback((sessionId: string): boolean => {
    const entry = entries.find(
      (item) =>
        !item.comparisonId &&
        (item.kind === "topic" || (aggregateAll && item.kind === "main")) &&
        item.sessionId === sessionId,
    );
    if (!entry) return false;
    const isCurrentlyVisible = visibleEntries.some(
      (item) => item.runId === entry.runId,
    );
    if (!isCurrentlyVisible) {
      pendingRevealTopic.current = sessionId;
      setTopicFilter("all");
      setTopicFacets(EMPTY_TOPIC_FACETS);
      return true;
    }
    scroller.current?.scrollToMessage(embedded.get(sessionId)?.parentId ?? entry.runId, "center");
    pulseTopic(sessionId);
    return true;
  });

  useEffect(() => {
    const targetId = pendingRevealTopic.current;
    if (!targetId) return;
    const entry = visibleEntries.find(
      (item) =>
        !item.comparisonId &&
        (item.kind === "topic" || (aggregateAll && item.kind === "main")) &&
        item.sessionId === targetId,
    );
    if (!entry) return;
    pendingRevealTopic.current = undefined;
    requestAnimationFrame(() => {
      scroller.current?.scrollToMessage(embedded.get(targetId)?.parentId ?? entry.runId, "center");
      pulseTopic(targetId);
    });
  }, [embedded, pulseTopic, scroller, visibleEntries]);

  const openTopicDiff = useCallback(
    (sessionId: string) => onOpenTopicTool(sourceTabId, sessionId, "diff"),
    [onOpenTopicTool, sourceTabId],
  );

  const openInlineTopicTool = useCallback(
    (
      kind: Parameters<TopicConversationProps["onOpenTool"]>[0],
      sessionId: string,
    ) => onOpenTopicTool(sourceTabId, sessionId, kind),
    [onOpenTopicTool, sourceTabId],
  );
  useLayoutEffect(() => {
    // An explicit expansion requests the reply editor even on a retained
    // panel. Simply switching Agents preserves the current draft destination.
    if (inlineTopic && !focus) return;
    pendingComposerFocus.current = false;
    setWritingNewTopic(false);
  }, [inlineTopic, focus]);
  const hasPendingTopicInsertion = Boolean(
    inlineTopic && composer?.insertions.get(inlineTopic),
  );
  useEffect(() => {
    if (hasPendingTopicInsertion) {
      setWritingNewTopic(false);
    }
  }, [hasPendingTopicInsertion]);
  useLayoutEffect(() => {
    if (!pendingComposerFocus.current) return;
    pendingComposerFocus.current = false;
    if (focusActiveComposerNow()) return;
    const frame = requestAnimationFrame(() => {
      focusActiveComposerNow();
    });
    return () => cancelAnimationFrame(frame);
  }, [inlineTopic, writingNewTopic, focusActiveComposerNow]);
  const handleToggleNewTopic = useEventCallback(() => {
    if (!inlineTopic) return;
    pendingComposerFocus.current = true;
    setWritingNewTopic((current) => !current);
  });
  const handleEditTopic = useEventCallback((session: Session, message: Run) => {
    onOpenTopic({ session, root: message });
    composer?.edit(session.id, message);
  });
  const handleOpenHandoffTopic = useEventCallback((run: Run) => {
    if (inlineTopic) {
      onExpand(run.sessionId);
    } else {
      setAnchor(undefined);
      setSendSyncSeq((seq) => seq + 1);
      onOpenRun(
        {
          chatId: run.chatId,
          sessionId: run.sessionId,
          runId: run.id,
          agentId: run.agentId,
          topic: true,
        },
        run.input,
      );
    }
  });
  const collapseTopic = useEventCallback((focusInput: boolean) => {
    if (!inlineTopic) return;
    // The corner action can also collapse a read-only or uploading composer.
    // Leave its draft alone when the composer itself cannot switch.
    if (
      aggregateAll &&
      (focusInput || panel.current?.querySelector(".composer-topic-zoom:enabled"))
    ) {
      transferComposerDraft(
        draftScope + inlineTopic,
        draftScope + draftChatId(agent.id),
        inlineTopic,
      );
    }
    // The list and the expanded topic can be separate retained panels.
    // Deliver focus to the destination through the workspace reveal request.
    onSelectTopic(
      agent.id,
      sourceTabId,
      undefined,
      focusInput ? "composer" : { expand: inlineTopic },
    );
  });
  const returnToCard = useCallback(() => collapseTopic(false), [collapseTopic]);
  const toggleTopicView = useEventCallback(() => {
    if (inlineTopic) collapseTopic(true);
    else if (recentTopic) onExpand(recentTopic.id);
  });
  const topicLauncher = useMemo(
    () => (inlineTopic ? { topicId: inlineTopic } : undefined),
    [inlineTopic],
  );
  const newTopicDraftSummary = useComposerDraftSummary(
    !aggregateAll && inlineTopic && !writingNewTopic ? sendChatId : undefined,
  );
  const replyDraftSummary = useComposerDraftSummary(
    !aggregateAll && inlineTopic && writingNewTopic ? inlineTopic : undefined,
  );
  const hasNewTopicDraft = Boolean(newTopicDraftSummary);
  const hasReplyDraft = Boolean(replyDraftSummary);
  const replyNewTopicToggle = useMemo<TopicLauncherToggle | undefined>(
    () =>
      inlineTopic
        ? {
            active: false,
            hasOtherDraft: hasNewTopicDraft,
            onToggle: handleToggleNewTopic,
          }
        : undefined,
    [inlineTopic, hasNewTopicDraft, handleToggleNewTopic],
  );
  const activeNewTopicToggle = useMemo<TopicLauncherToggle | undefined>(
    () =>
      inlineTopic
        ? {
            active: true,
            hasOtherDraft: hasReplyDraft,
            onToggle: handleToggleNewTopic,
          }
        : undefined,
    [inlineTopic, hasReplyDraft, handleToggleNewTopic],
  );
  useUnreadStart({
    active: enabled && !inlineTopic && !draftActive && !aggregateAll,
    ready: !!overview && !!latestPage,
    suppressed: !!(revealRun || revealComparison || topicToReveal || anchor) || find.open,
    sessionKey: main?.id,
    readCursor: lastReadCursor,
    unreadSequence,
    latestCursor: readCursor,
    runs: mainRuns,
    view,
  });
  const mainManualUnreadSequence =
    overview?.conversations.find((item) => item.id === main?.id)
      ?.manualUnreadSequence ?? 0;
  const mainEntryKey =
    visible &&
    enabled &&
    !inlineTopic &&
    !draftActive &&
    !aggregateAll &&
    !view.isPlaceholderData &&
    main
      ? main.id
      : "";
  const lastAcknowledgedMainEntryRef = useRef("");
  useEffect(() => {
    if (!mainEntryKey || !main) {
      lastAcknowledgedMainEntryRef.current = "";
      return;
    }
    if (lastAcknowledgedMainEntryRef.current === mainEntryKey) return;
    lastAcknowledgedMainEntryRef.current = mainEntryKey;
    const isUnread =
      unreadSequence > lastReadCursor ||
      (mainManualUnreadSequence > 0 &&
        mainManualUnreadSequence >= unreadSequence);
    if (!isUnread) return;
    const ack = Math.max(unreadSequence, lastReadCursor, 1);
    onRead(main.id, ack);
  }, [
    mainEntryKey,
    main,
    unreadSequence,
    lastReadCursor,
    mainManualUnreadSequence,
    onRead,
  ]);
  const revealTopicInScope =
    !revealTopic ||
    aggregateAll ||
    sessions.get(revealTopic)?.chatId === chatId ||
    agentOverview?.conversations.find((c) => c.id === revealTopic)?.chatId ===
      chatId;
  useRevealEntry(
    panel,
    revealComparison ||
      revealRun ||
      (topicToReveal && embedded.get(topicToReveal)?.parentId) ||
      (topicToReveal &&
        entries.find(
          (entry) =>
            entry.sessionId === topicToReveal ||
            entry.sourceTopicId === topicToReveal,
        )?.runId),
    enabled &&
      !draftActive &&
      hasOverview &&
      externalReveal &&
      revealTopicInScope,
    activeView,
    onRevealed,
    visible ? focusRevealedEntry : false,
    revealKey,
    revealRun && !revealComparison && !revealTopic ? "start" : "center",
    {
      anchor,
      target: revealComparison || revealRun || topicToReveal,
      setAnchor,
    },
    externalReveal && revealRun && revealHighlight
      ? {
          highlight: revealHighlight,
          missingMessage: t("tasks.sourceMessageUnavailable"),
        }
      : undefined,
  );
  const latestMainChangeRunId = useMemo(
    () => findLatestChangeRunId(mainRuns),
    [mainRuns],
  );
  const undoContextReset = useMutation({
    mutationFn: (resetId: string) => {
      if (!main) return Promise.reject(new Error("Missing main session"));
      return host.api<Session>(
        `/sessions/${main.id}/context-reset/undo`,
        { resetId },
        "POST",
      );
    },
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: ["chat", chatId] });
      if (main) {
        void host.client.invalidateQueries({ queryKey: ["session", main.id] });
      }
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      toast.success(t("context.resetUndone"));
    },
    onError: (err: Error) => toast.error(err.message),
  });
  const maxMainSequence = useMemo(
    () =>
      main?.contextResets?.length && !aggregateAll
        ? mainRuns.reduce((max, run) => Math.max(max, run.sequence), 0)
        : 0,
    [aggregateAll, main?.contextResets, mainRuns],
  );
  const timelineItems = useMemo(() => {
    type TimelineRowItem =
      | { rowKind: "entry"; entry: TimelineEntry }
      | { rowKind: "context-reset"; reset: ContextReset; isTrailing: boolean };
    const out: TimelineRowItem[] = [];
    // Search needs the original root entry to highlight its text.
    const rows =
      embedded.size && !find.open
        ? visibleEntries.filter(
            (e) => e.kind !== "topic" || !embedded.has(e.sessionId),
          )
        : visibleEntries;
    const resets =
      aggregateAll || !main?.contextResets?.length ? [] : main.contextResets;
    if (resets.length === 0) {
      for (const entry of rows) {
        out.push({ rowKind: "entry", entry });
      }
      return out;
    }
    const visibleMainRunIds = new Set(
      visibleEntries.filter((e) => e.kind === "main").map((e) => e.runId),
    );
    const byRunId = new Map<string, ContextReset[]>();
    const bySequence = new Map<number, ContextReset[]>();
    const trailing: ContextReset[] = [];
    const latestReset = resets.at(-1);
    for (const reset of resets) {
      if (reset.id === latestReset?.id && reset.afterSequence >= maxMainSequence) {
        trailing.push(reset);
        continue;
      }
      if (reset.afterRunId && visibleMainRunIds.has(reset.afterRunId)) {
        const list = byRunId.get(reset.afterRunId) ?? [];
        list.push(reset);
        byRunId.set(reset.afterRunId, list);
      } else {
        const list = bySequence.get(reset.afterSequence) ?? [];
        list.push(reset);
        bySequence.set(reset.afterSequence, list);
      }
    }
    for (const entry of rows) {
      out.push({ rowKind: "entry", entry });
      if (entry.kind === "main" && !entry.comparisonId) {
        const matched = [
          ...(byRunId.get(entry.runId) ?? []),
          ...(bySequence.get(entry.sequence) ?? []),
        ];
        for (const reset of matched) {
          out.push({ rowKind: "context-reset", reset, isTrailing: false });
        }
      }
    }
    for (const reset of trailing) {
      out.push({ rowKind: "context-reset", reset, isTrailing: true });
    }
    return out;
  }, [aggregateAll, embedded, find.open, main?.contextResets, maxMainSequence, visibleEntries]);
  const chatTimelineRowKey = useCallback(
    (
      item:
        | { rowKind: "context-reset"; reset: ContextReset }
        | { rowKind: "entry"; entry: TimelineEntry },
    ) => {
      if (item.rowKind === "context-reset") {
        return `context-reset:${item.reset.id}`;
      }
      if (item.entry.comparisonId) return item.entry.comparisonId;
      const run = runs.get(item.entry.runId) ?? liveRuns?.get(item.entry.runId);
      return run ? runSendKey(run) : runSendKey({ id: item.entry.runId });
    },
    [runs, liveRuns],
  );
  const renderTopic = useCallback((entry: TimelineEntry, background?: DelegatedRun) => {
    const session = sessions.get(entry.sessionId);
    const run = pickFresherRun(
      liveRuns?.get(entry.runId),
      runs.get(entry.runId),
    );
    if (!session || !run) return null;
    const topicDelegationSource = activeDelegations?.sources?.[session.id];
    const topicDelegationSenderName =
      topicDelegationSource && !topicDelegationSource.deviceId
        ? (agents.find((item) => item.id === topicDelegationSource.agentId)
            ?.name ?? topicDelegationSource.agentName)
        : topicDelegationSource?.agentName;
    return (
      <Topic
        key={runSendKey(run)}
        embedded={
          background
            ? {
                requests: activeRequestsList.filter(
                  (req) =>
                    req.status === "pending" &&
                    (req.sessionId === session.id ||
                      req.runId === background.runId ||
                      liveRuns?.get(req.runId)?.sessionId === session.id),
                ),
                summary: background.summary,
              }
            : undefined
        }
        session={session}
        root={run}
        agent={agent}
        agents={agents}
        defaultModel={agent.profile.model}
        activeRuns={
          aggregateAll
            ? emptyRuns
            : (activeRunsBySession.get(session.id) ?? emptyRuns)
        }
        hasLiveRun={aggregateAll ? liveSessionIds.has(session.id) : false}
        replyCount={entry.replyCount}
        previewRuns={topicPreviews.get(session.id)}
        previewUpdatedAt={activeView.dataUpdatedAt}
        enabled={enabled}
        selected={openTopics.includes(session.id)}
        pinned={pinnedTopicIds.has(session.id)}
        revealed={pulsedTopicId === session.id}
        foldedCleared={foldClearedCards}
        summary={topicSummaries.get(session.id)}
        delegationSource={topicDelegationSource}
        delegationSenderName={topicDelegationSenderName}
        onPinnedChange={onPinTopic}
        onClear={onClearTopic}
        onRestore={onRestoreTopic}
        onOpenDiff={openTopicDiff}
        onOpenChat={aggregateAll ? toggleChatFacet : selectSpecificChat}
        onRevealTopic={revealLocalTopic}
        onLocateTask={onLocateTask}
        onExpand={aggregateAll || !botChat ? onExpand : undefined}
        onOpen={onOpenTopic}
        onQuote={onOpenTopic}
        onForward={onForward}
        onEdit={handleEditTopic}
        onOpenRun={onOpenRun}
      />
    );
  }, [
    sessions, liveRuns, runs, activeDelegations, agents, activeRequestsList,
    agent, aggregateAll, activeRunsBySession, liveSessionIds, topicPreviews,
    activeView.dataUpdatedAt, enabled, openTopics, pinnedTopicIds, pulsedTopicId,
    foldClearedCards, topicSummaries, onPinTopic, onClearTopic, onRestoreTopic,
    openTopicDiff, toggleChatFacet, selectSpecificChat, revealLocalTopic,
    onLocateTask, botChat, onExpand, onOpenTopic, onForward, handleEditTopic,
    onOpenRun,
  ]);

  const activeRun = (overview?.runs ?? emptyRuns).find(
    (r) => r.sessionId === main?.id && active(r.status),
  );
  const latestMainRun = mainRuns.at(-1);
  const handleRenderDelegatedTopic = useCallback(
    (child: DelegatedRun) => {
      const link = embedded.get(child.sessionId);
      if (!link || !isBackgroundTopic(child, chatId)) return null;
      if (find.open || child !== link.child) return false;
      return renderTopic(link.entry, child);
    },
    [embedded, chatId, find.open, renderTopic],
  );
  const handleGetDelegatedTopicMeta = useCallback(
    (child: DelegatedRun): DelegatedTopicMeta | undefined => {
      const link = embedded.get(child.sessionId);
      if (!link || !isBackgroundTopic(child, chatId)) return undefined;
      const topicSession = sessions.get(link.entry.sessionId);
      if (!topicSession) return undefined;
      const topicRun = pickFresherRun(
        liveRuns?.get(link.entry.runId),
        runs.get(link.entry.runId),
      );
      const topicSummary = topicSummaries.get(topicSession.id);
      const hasPendingRequest = activeRequestsList.some(
        (req) =>
          req.status === "pending" &&
          (req.sessionId === topicSession.id ||
            req.runId === child.runId ||
            liveRuns?.get(req.runId)?.sessionId === topicSession.id),
      );
      return {
        sessionId: topicSession.id,
        title:
          topicTitle(topicSession, topicRun) || child.title || t("chat.topic"),
        lifecycle: topicSummary?.lifecycle,
        cleared: Boolean(topicSummary?.cleared),
        canClear: Boolean(topicSummary?.canClear && !agent.archived),
        unreadSequence: topicSummary?.unreadSequence ?? 0,
        hasPendingRequest,
      };
    },
    [embedded, chatId, sessions, liveRuns, runs, topicSummaries, activeRequestsList, t, agent.archived],
  );
  const handleClearDelegatedTopics = useCallback(
    (items: ClearableDelegatedTopic[]) => {
      if (!onClearTopic) return;
      for (const item of items) {
        onClearTopic(item.sessionId, item.unreadSequence, item.title);
      }
    },
    [onClearTopic],
  );
  const clearDelegatedTopicsProp =
    onClearTopic && !agent.archived ? handleClearDelegatedTopics : undefined;
  // Render callbacks need this render's data. Event callbacks only update after
  // commit and can leave memoized rows showing the previous topic snapshot.
  const renderCard = hasTopics ? renderTopic : undefined;
  const renderChild = embedded.size ? handleRenderDelegatedTopic : undefined;
  const childMeta = embedded.size ? handleGetDelegatedTopicMeta : undefined;
  const topicEnabledSig = hasTopics || comparisons.size > 0 ? enabled : false;
  const estimateChatItemSize = useCallback(
    (item: (typeof timelineItems)[number]) => {
      if (item.rowKind === "context-reset") return 44;
      const entry = item.entry;
      if (entry.comparisonId) return 420;
      const isCard =
        entry.kind === "topic" || (aggregateAll && entry.kind === "main");
      if (isCard) {
        const session = sessions.get(entry.sessionId);
        const summary = topicSummaries.get(entry.sessionId);
        const hasMetaLine = Boolean(
          summary?.chatSource ||
            summary?.diff ||
            summary?.linkedNotes.length ||
            session?.workingCopyName ||
            session?.opening?.autoCreated ||
            (session?.selection?.model &&
              agent.profile.model &&
              session.selection.model !== agent.profile.model) ||
            (session?.taskId && onLocateTask) ||
            session?.evidences?.length,
        );
        const hasRelations = Boolean(
          summary &&
            (summary.handoff ||
              summary.blocks.length > 0 ||
              summary.outgoingDelegations.length > 0 ||
              summary.relatedRefs.length > 0),
        );
        return estimateTopicCardHeight(
          topicPreviews.get(entry.sessionId)?.length ?? 0,
          foldClearedCards && !!summary?.cleared,
          pickFresherRun(liveRuns?.get(entry.runId), runs.get(entry.runId)),
          hasRelations,
          hasMetaLine,
        );
      }
      return estimateRunHeight(
        pickFresherRun(liveRuns?.get(entry.runId), runs.get(entry.runId)),
      );
    },
    [
      agent.profile.model,
      aggregateAll,
      foldClearedCards,
      liveRuns,
      onLocateTask,
      runs,
      sessions,
      topicPreviews,
      topicSummaries,
    ],
  );
  const handleUndoContextReset = useEventCallback((id: string) =>
    undoContextReset.mutate(id),
  );
  const handleOpenSourceTopic = useEventCallback(
    (entry: Pick<TimelineEntry, "runId" | "sourceTopicId">) =>
      sourceTopic.mutate(entry),
  );
  const renderChatTimelineRow = useCallback(
    (item: (typeof timelineItems)[number]) => {
      if (item.rowKind === "context-reset") {
        const latestResetId = main?.contextResets?.at(-1)?.id;
        const canUndoLatestReset =
          !activeRun && queuedRuns.length === 0 && !agent.archived;
        return (
          <MessageScrollerItem key={`context-reset:${item.reset.id}`}>
            <ContextResetDivider
              reset={item.reset}
              canUndo={
                canUndoLatestReset &&
                item.isTrailing &&
                item.reset.id === latestResetId &&
                item.reset.trigger !== "idle"
              }
              undoing={undoContextReset.isPending}
              onUndo={handleUndoContextReset}
            />
          </MessageScrollerItem>
        );
      }
      const entry = item.entry;
      const comparison =
        entry.comparisonId && comparisons.get(entry.comparisonId);
      if (comparison) {
        return (
          <ComparisonMessage
            key={comparison.id}
            comparison={comparison}
            enabled={topicEnabledSig}
            agents={agents}
            requests={activeRequestsList}
            archived={agent.archived}
            onOpenTopic={onOpenComparisonTopic}
            onOpenFile={onOpenFile}
            onQuote={quoteMessage}
            onForward={onForward}
          />
        );
      }
      const run = pickFresherRun(
        liveRuns?.get(entry.runId),
        runs.get(entry.runId),
      );
      const session = sessions.get(entry.sessionId);
      if (!run || !session) return null;
      const isCard =
        entry.kind === "topic" || (aggregateAll && entry.kind === "main");
      if (isCard) return renderCard?.(entry) ?? null;
      const children = delegations?.outgoing[run.id];
      return (
        <RunContent
          key={runSendKey(run)}
          run={
            run.id === activeRun?.id
              ? withPendingSteers(run, pendingSteerRuns)
              : run
          }
          agent={agent}
          session={session}
          onOpenFile={onOpenFile}
          agents={agents}
          delegatedRuns={children}
          renderDelegatedTopic={
            children ? renderChild : undefined
          }
          getDelegatedTopicMeta={
            children ? childMeta : undefined
          }
          onClearDelegatedTopics={
            children?.length ? clearDelegatedTopicsProp : undefined
          }
          openTopicIds={children?.length ? openTopics : undefined}
          onOpenRun={onOpenRun}
          onOpenAgent={onOpenAgent}
          requests={requestsByRun.get(run.id) ?? emptyRequests}
          allRequests={activeRequestsList}
          resolvedQuestions={resolvedQuestionsByRun.get(run.id)}
          resolvedApprovals={resolvedApprovalsByRun?.get(run.id)}
          dockedRequestIds={dockedMainQuestionIds}
          sessionBusy={!!activeRun}
          showChangeActions={
            !botChat && entry.runId === latestMainChangeRunId
          }
          canRecover={entry.runId === latestMainRun?.id}
          onQuote={botChat ? undefined : quoteMessage}
          onForward={onForward}
          onEdit={botChat || !edit ? undefined : editMessage}
          onFork={
            !botChat &&
            !agent.archived &&
            run.status === "completed" &&
            !run.superseded
              ? handleForkRun
              : undefined
          }
          forkingRunId={
            forkFromRun.isPending ? forkFromRun.variables?.runId : undefined
          }
          sourceTopicId={entry.sourceTopicId}
          onOpenSourceTopic={
            !botChat && entry.sourceTopicId ? handleOpenSourceTopic : undefined
          }
          openingSourceTopic={sourceTopic.isPending}
        />
      );
    },
    [
      activeRequestsList,
      activeRun,
      agent,
      agents,
      aggregateAll,
      botChat,
      clearDelegatedTopicsProp,
      comparisons,
      delegations?.outgoing,
      dockedMainQuestionIds,
      edit,
      editMessage,
      forkFromRun.isPending,
      forkFromRun.variables?.runId,
      handleForkRun,
      childMeta,
      handleOpenSourceTopic,
      renderChild,
      handleUndoContextReset,
      latestMainChangeRunId,
      latestMainRun?.id,
      liveRuns,
      main?.contextResets,
      onForward,
      onOpenAgent,
      onOpenComparisonTopic,
      onOpenFile,
      onOpenRun,
      openTopics,
      pendingSteerRuns,
      queuedRuns.length,
      quoteMessage,
      renderCard,
      requestsByRun,
      resolvedApprovalsByRun,
      resolvedQuestionsByRun,
      runs,
      sessions,
      sourceTopic.isPending,
      topicEnabledSig,
      undoContextReset.isPending,
    ],
  );
  const [stripMounted, setStripMounted] = useState(enabled);
  if (enabled && !stripMounted) setStripMounted(true);
  const prevInlineTopicRef = useRef(inlineTopic);
  const topicZoomAnimateRef = useRef(false);
  if (prevInlineTopicRef.current !== inlineTopic) {
    prevInlineTopicRef.current = inlineTopic;
    topicZoomAnimateRef.current = enabled;
  } else if (!enabled) {
    topicZoomAnimateRef.current = false;
  }
  if (!hasOverview) {
    return activeView.error ? (
      <ErrorNotice error={activeView.error} retry={() => void activeView.refetch()} />
    ) : (
      <Loading />
    );
  }
  if (draftActive) {
    return (
      <div className="chat-panel" ref={panel}>
        {showSwitcher && (
          <ChatActiveStrip
            agentName={agent.name}
            currentChatId=""
            currentChatTitle=""
            switchGroups={switchGroups}
            aggregateAll={false}
            canAggregate={canAggregate}
            draftActive
            onSelectAggregate={selectAggregate}
            onSelectChat={selectSpecificChat}
            onSelectTopic={onExpand}
            onDetachChat={onDetachChat}
            onPrefetchChat={onPrefetchChat}
            onCancelDraft={chatId || activeChats.length > 0 ? cancelDraft : undefined}
            onSearchMessages={onSearchMessages}
            showTopicFilters={false}
            filter={topicFilter}
            counts={topicFilterCounts}
            onFilterChange={setTopicFilter}
            foldCleared={foldCleared}
            onFoldClearedChange={setFoldCleared}
          />
        )}
        <div className="chat-view-content">
          <NewChat
            defaultToMain={defaultToMain}
            visible={visible}
            agent={agent}
            agents={agents}
            onSent={(createdChatId) => onDraftSent?.(createdChatId)}
          />
        </div>
      </div>
    );
  }
  const effectiveChatMeta =
    chatMeta ??
    (aggregateAll || inlineTopic
      ? (chatsById.get(chatId) ?? agentOverview?.chats[0])
      : undefined);
  if (!effectiveChatMeta)
    return activeView.error ? (
      <ErrorNotice error={activeView.error} retry={() => void activeView.refetch()} />
    ) : (
      <Loading />
    );
  const { taskId } = effectiveChatMeta;
  const source = delegations?.source;
  const sender = agents.find((item) => item.id === source?.agentId);
  const pausedMainRun = (overview?.runs ?? emptyRuns).find(
    (run) => run.sessionId === main?.id && run.status === "paused",
  );
  const resumableMainRun =
    pausedMainRun ??
    (!activeRun && latestMainRun && canContinueRun(latestMainRun, main)
      ? latestMainRun
      : undefined);
  const currentChatSummary = activeChats.find(
    (item) => item.entry.chat.id === chatId,
  );
  const currentChatTitle = displayChatTitle(effectiveChatMeta, t);
  const currentChatBadge = classifyChatSource(effectiveChatMeta).badge;
  const mainConv = main
    ? agentOverview?.conversations.find((c) => c.id === main.id)
    : undefined;
  const mainSessionPinned = Boolean(
    main && (pinnedTopicIds.has(main.id) || (mainConv?.pinnedAt ?? 0) > 0),
  );
  const sendChatMeta =
    sendChatId && sendChatId !== chatId
      ? (agentOverview?.chats.find((c) => c.id === sendChatId) ??
        chatsById.get(sendChatId) ??
        effectiveChatMeta)
      : effectiveChatMeta;
  const sendChatReadOnlyBot = isReadOnlyBotChannel(
    sendChatMeta.channel,
    channelSummaries,
  );
  const composerReadOnlyBot = !aggregateAll && sendChatReadOnlyBot;
  const aggregateDraftAgentId =
    aggregateAll && (!sendChatId || sendChatReadOnlyBot)
      ? agent.id
      : undefined;
  const launchingNewTopic = Boolean(
    !aggregateAll && inlineTopic && writingNewTopic && !composerReadOnlyBot,
  );
  const composerHasHistory =
    Boolean(main) &&
    (mainRuns.some((run) => isSettledHistoryStatus(run.status)) ||
      Boolean(view.hasNextPage));
  const launcherComposerProps = launchingNewTopic
    ? {
        agentId: agent.id,
        agents,
        chatId: sendChatId,
        topicLauncher,
        newTopicToggle: activeNewTopicToggle,
        session: main,
        profile: agent.profile,
        activeRun,
        resumableRun: resumableMainRun,
        queuedRuns,
        hasActiveDelegations: composerHasActiveMainDelegations,
        hasHistory: composerHasHistory,
        archived: agent.archived,
        visible: enabled,
        onSent,
        onOpenHandoffTopic: handleOpenHandoffTopic,
      }
    : undefined;
  return (
    <SubagentInspectorShell
      scopeKey={`${chatId}:${inlineTopic ?? "main"}`}
      runs={inlineTopic ? emptyRuns : mainRuns}
      delegations={delegations}
      requests={activeRequestsList}
      chatId={chatId}
      sessionId={main?.id}
      onOpenRun={onOpenRun}
    >
    <div
      className={inlineTopic ? "chat-panel chat-topic-view" : "chat-panel"}
      ref={panel}
      data-topic-view={aggregateAll ? (inlineTopic ? "detail" : "list") : undefined}
      data-topic-view-animate={
        aggregateAll && topicZoomAnimateRef.current ? "true" : undefined
      }
      data-clip-host={host.id}
      data-clip-composer={
        !inlineTopic && !composerReadOnlyBot && !agent.archived
          ? aggregateAll
            ? draftChatId(agent.id)
            : sendChatId
          : undefined
      }
      onKeyDown={(event) => {
        if (
          (!inlineTopic && !aggregateAll) ||
          composerReadOnlyBot ||
          agent.archived ||
          !event.altKey ||
          event.ctrlKey ||
          event.metaKey ||
          event.shiftKey ||
          event.code !== "KeyT"
        ) {
          return;
        }
        const target = event.target;
        if (
          target instanceof HTMLElement &&
          target.closest('[role="dialog"], .conversation-find-bar')
        ) {
          return;
        }
        const toggle = panel.current?.querySelector<HTMLButtonElement>(
          aggregateAll ? ".composer-topic-zoom" : ".composer-new-topic-toggle",
        );
        if (!toggle || toggle.disabled) return;
        event.preventDefault();
        toggle.click();
      }}
    >
      {!aggregateAll && effectiveChatMeta.localOnly && (
        <span className="self-start px-3 text-xs text-muted-foreground">
          仅本机可见
        </span>
      )}
      <div key={inlineTopic ? "topic" : "list"} className="chat-view-content">
        {inlineTopic ? (
          <ChatTopicView
            {...props}
            chatId={
              sessions.get(inlineTopic)?.chatId ??
              agentOverview?.conversations.find((c) => c.id === inlineTopic)
                ?.chatId ??
              chatId
            }
            sessionId={inlineTopic}
            focusedPane={focusedPane}
            findRequestKey={
              findRequest?.scopeId === `topic:${inlineTopic}`
                ? findRequest.key
                : 0
            }
            onFindHandled={onFindHandled}
            lastReadCursor={expandedTopicReadCursor}
            unreadSequence={expandedTopicUnreadSequence}
            composerOverride={launcherComposerProps}
            newTopicToggle={
              composerReadOnlyBot || aggregateAll ? undefined : replyNewTopicToggle
            }
            topicZoom={
              aggregateAll
                ? { expanded: true, onToggle: toggleTopicView }
                : undefined
            }
            onSelect={onExpand}
            onCollapseTopic={returnToCard}
            onLocateTask={onLocateTask}
            onOpenTool={openInlineTopicTool}
          />
        ) : (
          <>
            {!showSwitcher ? null : stripMounted ? (
              <ChatActiveStrip
                agentName={agent.name}
                currentChatId={chatId}
                currentChatTitle={currentChatTitle}
                currentChatBadge={currentChatBadge}
                currentChatLocalOnly={Boolean(effectiveChatMeta.localOnly)}
                currentChatRunning={Boolean(currentChatSummary?.runningCount)}
                currentChatWaiting={Boolean(
                  (currentChatSummary?.waitingCount ?? 0) > 0 ||
                    currentChatSummary?.entry.status === "waiting_user",
                )}
                currentChatUnread={Boolean(
                  (currentChatSummary?.unreadCount ?? 0) > 0 ||
                    currentChatSummary?.entry.unread,
                )}
                temporaryChatId={mainSessionPinned ? undefined : temporaryChatId}
                switchGroups={switchGroups}
                aggregateAll={aggregateAll}
                canAggregate={canAggregate}
                mainSessionId={main?.id}
                mainSessionPinned={mainSessionPinned}
                onToggleMainPin={agent.archived ? undefined : onPinTopic}
                onSelectAggregate={selectAggregate}
                onSelectChat={standalone ? undefined : selectSpecificChat}
                onSelectTopic={standalone ? undefined : onExpand}
                onDetachChat={standalone ? undefined : onDetachChat}
                onPrefetchChat={standalone ? undefined : onPrefetchChat}
                onNewChat={
                  !defaultToMain && !standalone && !agent.archived
                    ? onNewChat
                    : undefined
                }
                onSearchMessages={standalone ? undefined : onSearchMessages}
                showTopicFilters={hasTopics}
                filter={topicFilter}
                counts={topicFilterCounts}
                onFilterChange={setTopicFilter}
                facets={topicFacets}
                onFacetsChange={setTopicFacets}
                sourceFacetOptions={sourceFacetOptions}
                chatFacetOptions={chatFacetOptions}
                pinnedFacetCount={pinnedFacetCount}
                localOnlyFacetCount={localOnlyFacetCount}
                foldCleared={foldCleared}
                onFoldClearedChange={setFoldCleared}
              />
            ) : (
              <div className="chat-active-strip" aria-hidden="true">
                <div className="chat-active-strip-grid" />
              </div>
            )}
            {!aggregateAll && source && (
              <div className="flex shrink-0 items-center border-b px-3 py-1">
                {source.deviceId ? (
                  <span className="inline-flex min-w-0 items-center gap-1.5 py-1 text-xs text-muted-foreground">
                    <Monitor className="size-3.5 shrink-0" aria-hidden />
                    <span className="truncate">
                      {t("chat.delegatedFromRemote", {
                        device: source.deviceName || source.deviceId,
                        agent: source.agentName || t("chat.delegationAgent"),
                      })}
                    </span>
                  </span>
                ) : (
                  <Button
                    variant="ghost"
                    size="sm"
                    className="min-w-0"
                    onClick={() => onOpenRun(source, source.title)}
                  >
                    <ArrowLeft data-icon="inline-start" />
                    <span className="truncate">
                      {sender
                        ? t("chat.backToDelegationBy", { agent: sender.name })
                        : t("chat.backToDelegation")}
                    </span>
                  </Button>
                )}
              </div>
            )}
            {!aggregateAll && taskId && (
              <div className="flex shrink-0 items-center border-b px-3 py-1">
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => onLocateTask(taskId)}
                >
                  <ArrowLeft data-icon="inline-start" />
                  {t("tasks.backToTask")}
                </Button>
              </div>
            )}
            {!aggregateAll && channel && (
              <div className="flex shrink-0 items-center justify-between gap-2 border-b px-3 py-1">
                <span className="text-xs text-muted-foreground">
                  {t(
                    botChat
                      ? "channels.privateChat"
                      : entries.some((entry) => entry.kind === "topic") &&
                          !entries.some((entry) => entry.kind === "main")
                        ? "personal.topicConversation"
                        : "personal.conversation",
                  )}
                </span>
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => onLocateChannel(channel)}
                >
                  {t("channels.settings")}
                </Button>
              </div>
            )}
            {!aggregateAll && (
              <SessionWatchBar
                watches={mainWatches}
                readOnly={agent.archived}
                onOpenAutomation={onOpenAutomation}
                leading={
                  linkedNotes.length > 0 ? (
                    <ConversationNoteLinks notes={linkedNotes} />
                  ) : undefined
                }
              />
            )}
            <div className="relative flex min-h-0 flex-1 flex-col overflow-hidden">
              {!preview.file && (
                <ConversationFindBar
                  open={find.open}
                  query={find.query}
                  current={find.current}
                  total={find.total}
                  searching={find.searching}
                  placeholder={t("conversationFind.placeholderChat")}
                  inputRef={find.inputRef}
                  onQueryChange={find.onQueryChange}
                  onNext={find.onNext}
                  onPrevious={find.onPrevious}
                  onClose={find.onClose}
                />
              )}
              {!activeLatestPage ? (
                activeView.error ? (
                  <ErrorNotice
                    error={activeView.error}
                    retry={() => void activeView.refetch()}
                  />
                ) : (
                  <Loading />
                )
              ) : (
                <ConversationFindContext.Provider value={find.contextValue}>
                  <MessageTimeline
                    items={timelineItems}
                    historyAnchor={anchor}
                    activitySequence={aggregateAll ? 0 : unreadSequence}
                    scrollToEndSeq={sendSyncSeq}
                    onVisibleEnd={visible && unreadSequence > lastReadCursor && !inlineTopic && !aggregateAll && hasMainMessages
                      ? acknowledgeMain : undefined}
                    tailContentSig={(() => {
                      const tailItem = timelineItems.at(-1);
                      if (!tailItem) return "";
                      if (tailItem.rowKind === "context-reset") {
                        return `context-reset:${tailItem.reset.id}`;
                      }
                      const tailEntry = tailItem.entry;
                      const tailRun = pickFresherRun(
                        liveRuns?.get(tailEntry.runId),
                        runs.get(tailEntry.runId),
                      );
                      return tailRun
                        ? `${tailRun.id}:${tailRun.status}:${tailRun.finishedAt ?? ""}:${tailRun.items.length}:${tailRun.items.at(-1)?.status ?? ""}:${tailRun.items.at(-1)?.text.length ?? 0}`
                        : tailEntry.runId;
                    })()}
                    itemKey={chatTimelineRowKey}
                    messageId={chatTimelineMessageId}
                    estimateItemSize={estimateChatItemSize}
                    className="chat-history"
              busy={
                activeView.isFetchingNextPage ||
                (!aggregateAll && !!activeRun && isWorking(activeRun.status))
              }
              inert={!!preview.file}
              bottomInset={composerDockHeight}
              overlay={<ImagePreview />}
              onLoadNewer={
                activeView.hasPreviousPage
                  ? () =>
                      void activeView.fetchPreviousPage({
                        cancelRefetch: false,
                      })
                  : undefined
              }
              loadingNewer={activeView.isFetching}
              onLatest={anchor ? () => setAnchor(undefined) : undefined}
              onLoadEarlier={
                activeView.hasNextPage &&
                !activeView.isFetching &&
                !activeView.error
                  ? () =>
                      void activeView.fetchNextPage({ cancelRefetch: false })
                  : undefined
              }
              notice={
                activeView.error && (
                  <ErrorNotice
                    error={activeView.error}
                    retry={() =>
                      void (activeView.isFetchPreviousPageError
                        ? activeView.fetchPreviousPage()
                        : activeView.isFetchNextPageError
                          ? activeView.fetchNextPage()
                          : activeView.refetch())
                    }
                  />
                )
              }
              empty={
                (topicFilter !== "all" || facetsActive) && entries.length > 0 ? (
                  <Empty>
                    <EmptyHeader>
                      <EmptyTitle>{t("chat.topicFilter.empty")}</EmptyTitle>
                    </EmptyHeader>
                    <EmptyContent>
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        onClick={() => {
                          setTopicFilter("all");
                          setTopicFacets(EMPTY_TOPIC_FACETS);
                        }}
                      >
                        {t("chat.topicFilter.showAll")}
                      </Button>
                    </EmptyContent>
                  </Empty>
                ) : (
                  <Empty>
                  <EmptyHeader>
                    <EmptyMedia variant="icon">
                      <MessageCircle />
                    </EmptyMedia>
                    <EmptyTitle>
                      {channel
                        ? t(
                            feishuHistoryChat
                              ? "channels.history"
                              : botChat
                                ? "channels.firstMessage"
                                : "personal.first",
                          )
                        : t("chat.welcome", { name: agent.name })}
                    </EmptyTitle>
                    {!channel && (
                      <EmptyDescription>
                        {t("chat.description")}
                      </EmptyDescription>
                    )}
                  </EmptyHeader>
                  {!channel && (
                    <EmptyContent className="flex-row flex-wrap justify-center">
                      <Badge variant="outline">
                        {providers.data?.find(
                          (provider) => provider.id === agent.profile.provider,
                        )?.name ?? agent.profile.provider}
                      </Badge>
                      <Badge variant="outline">{t("common.local")}</Badge>
                      <Badge
                        variant="outline"
                        className="max-w-full"
                        title={
                          agent.profile.roots.find(
                            (r) => r.id === agent.profile.primaryRootId,
                          )?.path
                        }
                      >
                        <span className="truncate">
                          {agent.profile.roots
                            .find((r) => r.id === agent.profile.primaryRootId)
                            ?.path.split(/[\\/]/)
                            .pop()}
                        </span>
                      </Badge>
                    </EmptyContent>
                  )}
                </Empty>
                )
              }
            >
              {renderChatTimelineRow}
                  </MessageTimeline>
                </ConversationFindContext.Provider>
              )}
            </div>
          </>
        )}
      </div>
      {!inlineTopic && <ComposerDockBackdrop />}
      {composerReadOnlyBot ? (
        <div
          ref={composerDockRef}
          className="chat-composer-wrap composer-dock-floating"
        >
          <ComposerDockSlot />
          <BackgroundTasksDock run={activeRun} disabled={agent.archived} readOnly />
          <ActiveDelegationsBar
            chatId={chatId}
            sessionId={main?.id}
            delegations={delegations}
            sessionRuns={mainRuns}
            agents={agents}
            requests={activeRequestsList}
            onOpenRun={onOpenRun}
          />
          {!inlineTopic && (
            <PendingQuestionPanel
              requests={mainQuestions}
              runs={mainRuns}
              visible={enabled}
            />
          )}
          <QueuedMessages
            runs={queuedRuns}
            activeRun={activeRun}
            queuePaused={main?.queuePaused}
            disabled={agent.archived}
          />
          {(feishuActiveHere ||
            (activeRun &&
              (isWorking(activeRun.status) ||
                activeRun.status === "waiting_user"))) && (
            <div className="flex justify-center">
              <div className="composer-dock-pill flex-wrap">
                {feishuActiveHere && (
                  <p className="text-xs text-muted-foreground">
                    {t("channels.continueInFeishu")}
                  </p>
                )}
                {activeRun &&
                  (isWorking(activeRun.status) ||
                    activeRun.status === "waiting_user") && (
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={
                        stop.isPending || activeRun.status === "cancelling"
                      }
                      onClick={() => stop.mutate(activeRun.id)}
                    >
                      {t("chat.stop")}
                    </Button>
                  )}
              </div>
            </div>
          )}
        </div>
      ) : !inlineTopic ? (
        <div
          ref={composerDockRef}
          className="chat-composer-wrap composer-dock-floating"
        >
          <ComposerDockSlot />
          {!aggregateAll && (
            <>
              {!singleMainChat && (
                <ActiveDelegationsBar
                  chatId={sendChatId}
                  sessionId={main?.id}
                  delegations={delegations}
                  sessionRuns={mainRuns}
                  agents={agents}
                  requests={activeRequestsList}
                  onOpenRun={onOpenRun}
                />
              )}
              <PendingQuestionPanel
                requests={mainQuestions}
                runs={mainRuns}
                visible={enabled}
              />
              <BackgroundTasksDock run={activeRun} disabled={agent.archived} />
            </>
          )}
          <Composer
            agentId={agent.id}
            agents={agents}
            chatId={aggregateDraftAgentId ? "" : sendChatId}
            draftAgentId={aggregateDraftAgentId}
            draftKeyOverride={draftKeyOverride}
            renderedTopicCommandId={renderedTopicCommandId}
            defaultToMain={defaultToMain && !aggregateAll}
            newSessionOnly={aggregateAll}
            topicZoom={
              aggregateAll
                ? {
                    expanded: false,
                    title: recentTopic?.title,
                    onToggle: recentTopic ? toggleTopicView : undefined,
                  }
                : undefined
            }
            session={aggregateAll ? undefined : main}
            profile={agent.profile}
            activeRun={aggregateAll ? undefined : activeRun}
            resumableRun={aggregateAll ? undefined : resumableMainRun}
            queuedRuns={aggregateAll ? emptyRuns : queuedRuns}
            hasActiveDelegations={
              aggregateAll ? false : composerHasActiveMainDelegations
            }
            hasHistory={aggregateAll ? false : composerHasHistory}
            archived={agent.archived}
            visible={enabled}
            onSent={onSent}
            onOpenHandoffTopic={handleOpenHandoffTopic}
          />
        </div>
      ) : null}
    </div>
    </SubagentInspectorShell>
  );
}
