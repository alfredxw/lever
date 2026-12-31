import {
  memo,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type ReactNode,
} from "react";
import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  type InfiniteData,
  type UseInfiniteQueryResult,
} from "@tanstack/react-query";
import { AnimatePresence, motion } from "motion/react";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";
import {
  ArrowLeft,
  ArrowRight,
  BookmarkPlus,
  Check,
  ChevronRight,
  CircleCheck,
  CirclePause,
  CircleX,
  Clock,
  CornerDownRight,
  CornerUpLeft,
  EllipsisVertical,
  GitBranch,
  GitFork,
  Link2,
  ListTodo,
  LoaderCircle,
  Maximize2,
  MessageCircle,
  Minimize2,
  Monitor,
  Moon,
  NotebookPen,
  PencilLine,
  Pin,
  RotateCcw,
  Square,
  SquareKanban,
} from "lucide-react";
import { active, fetchLocalOverview } from "@/api/client";
import { mergeRunSnapshot } from "@/api/runProgress";
import { useHost } from "@/api/hostContext";
import type {
  Agent,
  DelegationTarget,
  Overview,
  Request,
  Run,
  Session,
  SessionHandoff,
  SessionRuns,
  SessionView,
  TopicOpening,
  TopicSource,
  MessageQuote,
} from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { RequestCard } from "./RequestCard";
import { Button } from "@/components/ui/button";
import {
  type MessagePositions,
  MessageScrollerItem,
  MessageScrollerProvider,
  MessageTimeline,
  useFloatingDockHeight,
} from "@/components/ui/message-scroller";
import {
  isSavedMessagePositionFresh,
  resolveVisibleReadCursor,
} from "@/components/ui/messageScrollerState";
import { ChatSourceIcon } from "@/components/workbench/ChatSourceIcon";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { useGitRoots } from "@/features/diff/useGitRoots";
import { findLatestChangeRunId } from "@/features/diff/changeActions";
import {
  isReadOnlyBotChannel,
  useChannelSummaries,
} from "@/features/plugins/channelQuery";
import {
  ConversationNoteLinks,
  useLinkedNotes,
} from "@/features/tasks/ConversationNoteLinks";
import { usePrefersReducedMotion } from "@/hooks/usePrefersReducedMotion";
import { cn } from "@/lib/utils";
import { Composer, type TopicLauncherToggle, type TopicZoom } from "./Composer";
import {
  ComposerDockBackdrop,
  ComposerDockSlot,
} from "./ComposerDockSlot";
import { isSettledHistoryStatus } from "./composerActions";
import type { OpenChatFile } from "./ChatResponse";
import { ComposerContext } from "./ComposerContext";
import { displayChatTitle } from "./conversationTitle";
import {
  ImagePreview,
  ImagePreviewProvider,
  useImagePreview,
} from "./ImagePreview";
import { Item, ItemContent, ItemGroup, ItemMedia } from "@/components/ui/item";
import { Separator } from "@/components/ui/separator";
import { UserMessage } from "./UserMessage";
import { canRecoverRun, RunRecoveryButton } from "./RunRecoveryButton";
import { canContinueRun, interruptReply } from "./runControls";
import { mergeTopicRuns, runSendKey } from "@/api/sendCache";
import { canEditSentMessage, RunContent } from "./RunContent";
import {
  partitionSessionQueuedRuns,
  withPendingSteers,
} from "./queueModel";
import { estimateRunHeight } from "./estimateRunHeight";
import {
  PendingQuestionPanel,
  selectSessionQuestions,
} from "./PendingQuestionPanel";
import { groupResolvedQuestionsByRun } from "./questionState";
import { isWorking, RunStatus } from "./RunStatus";
import { useRevealEntry } from "./useRevealEntry";
import type { ClipHighlight } from "./conversationFindDom";
import { useUnreadStart } from "./useUnreadStart";
import type { OpenRun } from "./DelegatedTasks";
import { classifyDelegatedRowState } from "./delegatedTasksModel";
import { formatCompactTime } from "./messageTime";
import { formatDuration } from "./RunWork";
import "./delegatedTasks.css";
import {
  ActiveDelegationsBar,
  isDelegatedRunActive,
  selectSessionDelegations,
} from "./ActiveDelegationsBar";
import { BackgroundTasksDock } from "./BackgroundTasksDock";
import { SubagentInspectorShell } from "./SubagentInspector";
import { useConversationContentReady } from "@/components/workbench/useConversationSwitchGate";
import { useEventCallback } from "@/hooks/useEventCallback";
import { useFocusComposer } from "./useFocusComposer";
import { TopicOpeningContent, TopicSourceContent } from "./TopicSourceContent";
import {
  ForkBoundaryDivider,
  InheritedTruncatedBanner,
} from "./InheritedContextPanel";
import {
  PinEvidencePopover,
  SessionEvidencePills,
} from "./SessionEvidences";
import { SessionWatchPills, useSessionWatches } from "./SessionWatchBar";
import {
  TopicPromoteWorkItemPopover,
  TopicWorkItemRibbon,
  useTopicWorkItemState,
} from "./TopicWorkItemRibbon";
import { buildTopicPreview } from "./topicPreview";
import {
  summarizeTopicDiff,
  type TopicListItemSummary,
} from "./topicListModel";
import { WaitingDependencies } from "./WaitingDependencies";
import { formatChannelOrigin } from "./conversationTitle";
import {
  chatDelegationsQuery,
  conversationIntent,
  inheritedRunsQuery,
  seedOrPrefetchInheritedRuns,
  sessionQuery,
  topicPreviewQuery,
  topicHistoryQuery,
  useChatActivity,
  useSessionLiveRuns,
} from "./queries";
import {
  ConversationFindBar,
  useConversationFind,
} from "./ConversationFindBar";
import {
  countLocalRunMatches,
  countLocalTopicSourceMatches,
  type FindEntryHit,
} from "./conversationFindModel";

type TopicProps = {
  session: Session;
  root: Run;
  agent: Agent;
  activeRuns: Run[];
  hasLiveRun?: boolean;
  replyCount: number;
  previewRuns?: Run[];
  previewUpdatedAt?: number;
  enabled: boolean;
};

function TopicUserAvatar() {
  return (
    <span className="topic-avatar" aria-hidden="true">
      <svg viewBox="0 0 20 20" fill="currentColor">
        <circle cx="10" cy="7.4" r="3.2" />
        <path d="M3.6 20v-1.4c0-3.42 2.86-6.2 6.4-6.2s6.4 2.78 6.4 6.2V20Z" />
      </svg>
    </span>
  );
}

export function topicTitle(
  session: Session,
  root?: Pick<Run, "input" | "quote" | "attachments" | "references">,
) {
  return (
    session.title ||
    root?.input ||
    root?.quote?.text ||
    root?.attachments[0]?.name ||
    root?.references?.[0]?.name
  );
}

const emptyRuns: Run[] = [];
const emptyRequests: Request[] = [];

type EmbeddedTopic = {
  requests: Request[];
  summary?: string;
};

function useDelegatedElapsed(working: boolean, startedAt?: string) {
  const { t } = useTranslation();
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!working || !startedAt) return;
    setNow(Date.now());
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [working, startedAt]);
  if (!working || !startedAt) return undefined;
  const startMs = Date.parse(startedAt);
  if (!Number.isFinite(startMs)) return undefined;
  return formatDuration(Math.max(0, now - startMs), t);
}

function EmbeddedDelegatedRow({
  session,
  agent,
  title,
  status,
  lifecycle,
  selected,
  pinned,
  revealed,
  cleared,
  unread,
  canClear,
  unreadSequence,
  diff,
  replyCount,
  topicModel,
  message,
  error,
  startedAt,
  settledAt,
  requests,
  intent,
  onOpen,
  onOpenDiff,
  onPinnedChange,
  onClear,
  onRestore,
}: {
  session: Session;
  agent: Agent;
  title: string;
  status: string;
  lifecycle?: TopicListItemSummary["lifecycle"];
  selected: boolean;
  pinned: boolean;
  revealed?: boolean;
  cleared: boolean;
  unread: boolean;
  canClear: boolean;
  unreadSequence: number;
  diff?: TopicListItemSummary["diff"];
  replyCount: number;
  topicModel: string;
  message?: string;
  error?: string;
  startedAt?: string;
  settledAt?: string;
  requests: Request[];
  intent: ReturnType<typeof conversationIntent>;
  onOpen: () => void;
  onOpenDiff?: (sessionId: string) => void;
  onPinnedChange: (sessionId: string, pinned: boolean) => void;
  onClear?: (sessionId: string, unreadSequence: number, title: string) => void;
  onRestore?: (sessionId: string, title: string) => void;
}) {
  const { t, i18n } = useTranslation();
  const rowState = classifyDelegatedRowState({
    status,
    lifecycle,
    hasPendingRequest: requests.length > 0,
    unread,
    cleared,
  });
  const elapsed = useDelegatedElapsed(rowState === "running", startedAt);
  const compactTime =
    rowState !== "running" && rowState !== "waiting" && rowState !== "queued"
      ? formatCompactTime(settledAt, i18n.language)
      : "";

  const diffControl =
    diff && onOpenDiff ? (
      <button
        type="button"
        className="delegated-row-diff"
        title={t("chat.topicOpenDiff")}
        onClick={() => onOpenDiff(session.id)}
      >
        <span className="text-(--diff-added)">+{diff.additions}</span>
        <span className="text-(--diff-removed)">-{diff.deletions}</span>
      </button>
    ) : null;

  if (rowState === "cleared") {
    return (
      <div
        className="delegated-row"
        data-session-id={session.id}
        data-status={status}
        data-state="cleared"
        data-selected={selected || undefined}
        data-revealed={revealed || undefined}
        data-cleared="true"
      >
        <div className="delegated-row-cleared-line">
          <span className="delegated-row-cleared-icon" aria-hidden="true">
            <CircleCheck className="size-3.5" />
          </span>
          <button
            type="button"
            className="delegated-row-trigger delegated-row-cleared-title"
            aria-label={t("chat.openTopic", { title })}
            aria-current={selected ? "true" : undefined}
            onClick={onOpen}
            {...intent}
          >
            {title}
          </button>
          <div className="delegated-row-aside">
            {diffControl}
            {onRestore && !agent.archived && (
              <Button
                type="button"
                variant="ghost"
                size="xs"
                onClick={() => onRestore(session.id, title)}
              >
                <RotateCcw className="size-3" />
                {t("chat.topicAction.restore")}
              </Button>
            )}
            <span className="delegated-row-chevron" aria-hidden="true">
              <ChevronRight className="size-3.5" />
            </span>
          </div>
        </div>
      </div>
    );
  }

  const stateCue = (() => {
    switch (rowState) {
      case "running":
        return (
          <span className="delegated-row-cue tabular-nums" data-cue="running">
            <LoaderCircle
              className="size-3 animate-spin motion-reduce:animate-none"
              aria-hidden="true"
            />
            <span>{elapsed || t("chat.topicStatus.running")}</span>
          </span>
        );
      case "waiting":
        return (
          <span className="delegated-row-cue" data-cue="waiting">
            <span className="delegated-row-dot" data-dot="waiting" aria-hidden="true" />
            <span>{t("chat.topicStatus.waiting")}</span>
          </span>
        );
      case "failed":
        return (
          <span className="delegated-row-cue" data-cue="failed">
            <CircleX className="size-3" aria-hidden="true" />
            <span>{t("chat.topicStatus.failed")}</span>
          </span>
        );
      case "unread":
        return (
          <span
            className="delegated-row-dot"
            data-dot="unread"
            title={t("chat.topicStatus.unread")}
            aria-label={t("chat.topicStatus.unread")}
          />
        );
      case "queued":
        return (
          <span className="delegated-row-cue">
            <span>{t("chat.topicStatus.queued")}</span>
          </span>
        );
      case "paused":
        return (
          <span className="delegated-row-cue">
            <span>{t("status.paused")}</span>
          </span>
        );
      case "interrupted":
        return (
          <span className="delegated-row-cue">
            <span>{t("status.interrupted")}</span>
          </span>
        );
      default:
        return null;
    }
  })();

  const contextParts: ReactNode[] = [];
  if (session.workingCopyName) {
    contextParts.push(
      <span key="branch" className="delegated-row-context-item">
        <GitBranch className="size-3 shrink-0" aria-hidden="true" />
        <span className="max-w-40 truncate">{session.workingCopyName}</span>
      </span>,
    );
  }
  if (topicModel) {
    contextParts.push(
      <span key="model" className="max-w-36 truncate">
        {topicModel}
      </span>,
    );
  }
  if (replyCount > 0) {
    contextParts.push(
      <span key="replies" className="delegated-row-context-item tabular-nums">
        <MessageCircle className="size-3 shrink-0" aria-hidden="true" />
        <span>{replyCount}</span>
      </span>,
    );
  }
  if (compactTime) {
    contextParts.push(
      <span key="time" className="tabular-nums">
        {compactTime}
      </span>,
    );
  }

  return (
    <div
      className="delegated-row"
      data-session-id={session.id}
      data-status={status}
      data-state={rowState}
      data-selected={selected || undefined}
      data-revealed={revealed || undefined}
    >
      <div className="delegated-row-top">
        <span className="delegated-row-avatar">
          <AgentAvatar agent={agent} size="sm" />
        </span>
        <div className="delegated-row-title-wrap">
          <button
            type="button"
            className="delegated-row-trigger"
            aria-label={t("chat.openTopic", { title })}
            aria-current={selected ? "true" : undefined}
            onClick={onOpen}
            {...intent}
          >
            {title}
          </button>
          {stateCue}
        </div>
        <div className="delegated-row-aside">
          {diffControl}
          {!agent.archived && (
            <div
              className="delegated-row-hover-tools"
              data-pinned={pinned || undefined}
            >
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-pressed={pinned}
                aria-label={t("chat.pinTopic")}
                title={t(pinned ? "agents.unpinConversation" : "chat.pinTopic")}
                onClick={() => onPinnedChange(session.id, !pinned)}
              >
                <Pin className={cn(pinned && "fill-current")} />
              </Button>
              {canClear && onClear && (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t("chat.topicAction.clear")}
                  title={t("chat.topicAction.clear")}
                  onClick={() => onClear(session.id, unreadSequence, title)}
                >
                  <Check />
                </Button>
              )}
            </div>
          )}
          <span className="delegated-row-chevron" aria-hidden="true">
            <ChevronRight className="size-3.5" />
          </span>
        </div>
      </div>

      {(error || message || contextParts.length > 0) && (
        <div className="delegated-row-body">
          {(error || message) && (
            <p
              className={cn(
                "delegated-row-summary line-clamp-2",
                error && "is-error",
              )}
            >
              {error || message}
            </p>
          )}
          {contextParts.length > 0 && (
            <div className="delegated-row-context">
              {contextParts.map((part, idx) => (
                <span key={idx} className="inline-flex min-w-0 items-center gap-1.5">
                  {idx > 0 && (
                    <span className="delegated-row-sep" aria-hidden="true">
                      ·
                    </span>
                  )}
                  {part}
                </span>
              ))}
            </div>
          )}
        </div>
      )}

      {requests.length > 0 && (
        <div className="delegated-row-requests">
          {requests.map((request) => (
            <RequestCard key={request.id} request={request} />
          ))}
        </div>
      )}
    </div>
  );
}

export const Topic = memo(function Topic({
  embedded,
  selected,
  pinned,
  revealed,
  foldedCleared,
  summary,
  agents,
  defaultModel,
  delegationSource,
  delegationSenderName,
  onPinnedChange,
  onClear,
  onRestore,
  onOpenDiff,
  onOpenChat,
  onRevealTopic,
  onLocateTask,
  onExpand,
  onOpen,
  onQuote,
  onForward,
  onEdit,
  onOpenRun,
  ...props
}: TopicProps & {
  embedded?: EmbeddedTopic;
  selected: boolean;
  pinned: boolean;
  revealed?: boolean;
  foldedCleared?: boolean;
  summary?: TopicListItemSummary;
  agents?: readonly Agent[];
  defaultModel?: string;
  delegationSource?: DelegationTarget;
  delegationSenderName?: string;
  onPinnedChange: (sessionId: string, pinned: boolean) => void;
  onClear?: (sessionId: string, unreadSequence: number, title: string) => void;
  onRestore?: (sessionId: string, title: string) => void;
  onOpenDiff?: (sessionId: string) => void;
  onOpenChat?: (chatId: string, title: string) => void;
  onRevealTopic?: (sessionId: string) => boolean | void;
  onLocateTask?: (taskId: string) => void;
  onExpand?: (sessionId: string) => void;
  onOpen: (view: SessionView) => void;
  onQuote: (view: SessionView, message: MessageQuote) => void;
  onForward?: (message: MessageQuote) => void;
  onEdit: (session: Session, message: Run) => void;
  onOpenRun?: OpenRun;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const composer = useContext(ComposerContext);
  const {
    session,
    root: propRoot,
    agent,
    activeRuns: propActiveRuns,
    hasLiveRun,
    previewRuns,
    previewUpdatedAt,
  } = props;
  const liveSessionRuns = useSessionLiveRuns(
    session.id,
    props.enabled && Boolean(hasLiveRun),
  );
  const activeRuns = hasLiveRun ? liveSessionRuns : propActiveRuns;
  const root = useMemo(
    () => {
      // The overview refetch can still say "starting" after the timeline
      // has received streaming text or even the entire reply.
      const live = activeRuns.find((run) => run.id === propRoot.id);
      return live ? mergeRunSnapshot(live, propRoot) : propRoot;
    },
    [activeRuns, propRoot],
  );
  const handleOpen = useCallback(
    () => onOpen({ session, root }),
    [onOpen, session, root],
  );
  const handleQuote = useCallback(
    (message: MessageQuote) => onQuote({ session, root }, message),
    [onQuote, session, root],
  );
  const handleEdit = useCallback(
    (message: Run) => onEdit(session, message),
    [onEdit, session],
  );
  const handleEditRoot = useCallback(
    () => onEdit(session, root),
    [onEdit, session, root],
  );
  const handleExpand = useCallback(
    () => onExpand?.(session.id),
    [onExpand, session.id],
  );
  const query = useQuery({
    ...topicPreviewQuery(session.id),
    initialData: previewRuns ? { runs: previewRuns, cursor: 0 } : undefined,
    initialDataUpdatedAt: previewRuns ? previewUpdatedAt : undefined,
    subscribed: props.enabled,
    enabled:
      props.enabled &&
      (props.replyCount > 0 ||
        activeRuns.some(
          (run) =>
            run.sessionId === session.id &&
            run.id !== root.id &&
            active(run.status),
        )),
  });
  const runs = useMemo(
    () => mergeTopicRuns(session.id, root, query.data?.runs ?? [], activeRuns),
    [session.id, root, query.data?.runs, activeRuns],
  );
  const intent = conversationIntent(session, host.client);
  const latest = runs.at(-1) ?? root;
  const preview = useMemo(
    () =>
      buildTopicPreview({
        root,
        runs,
        replyCount: props.replyCount,
        previewLoaded: !query.isPending,
      }),
    [root, runs, props.replyCount, query.isPending],
  );
  const title = topicTitle(session, root) || t("chat.topic");
  const channelSource = formatChannelOrigin(session.channel, t);
  const channelDelivery =
    latest.channel &&
    (latest.channel.status !== "pending" || !active(latest.status))
      ? latest.channel
      : undefined;
  const delegationOriginLabel = delegationSource
    ? delegationSource.deviceId
      ? t("chat.delegatedFromRemote", {
          device: delegationSource.deviceName || delegationSource.deviceId,
          agent: delegationSource.agentName || t("chat.delegationAgent"),
        })
      : t("chat.delegatedFromAgent", {
          agent:
            delegationSenderName ||
            delegationSource.agentName ||
            t("chat.delegationAgent"),
        })
    : "";
  const diff = useMemo(
    () => summary?.diff ?? summarizeTopicDiff(runs),
    [summary?.diff, runs],
  );
  const cleared = Boolean(summary?.cleared);
  const topicModel =
    session.selection?.model &&
    defaultModel &&
    session.selection.model !== defaultModel
      ? session.selection.model
      : "";
  const lifecycle = summary?.lifecycle;
  const isWaiting = lifecycle === "waiting_user";
  const isFailed = lifecycle === "failed";
  const pinFooterAction = useMemo(
    () =>
      !agent.archived ? (
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          aria-pressed={pinned}
          aria-label={t("chat.pinTopic")}
          title={t(pinned ? "agents.unpinConversation" : "chat.pinTopic")}
          onClick={() => onPinnedChange(session.id, !pinned)}
        >
          <Pin className={cn(pinned && "fill-current")} />
        </Button>
      ) : undefined,
    [agent.archived, onPinnedChange, pinned, session.id, t],
  );

  if (embedded) {
    const message =
      preview.items.filter((item) => !item.user).at(-1)?.text || embedded.summary;
    const status = embedded.requests.length
      ? "waiting_user"
      : lifecycle === "queued" ||
          lifecycle === "running" ||
          lifecycle === "waiting_user"
        ? lifecycle
        : latest.status;
    return (
      <EmbeddedDelegatedRow
        session={session}
        agent={agent}
        title={title}
        status={status}
        lifecycle={lifecycle}
        selected={selected}
        pinned={pinned}
        revealed={revealed}
        cleared={cleared}
        unread={Boolean(summary?.unread)}
        canClear={Boolean(summary?.canClear)}
        unreadSequence={summary?.unreadSequence ?? 0}
        diff={diff}
        replyCount={props.replyCount}
        topicModel={topicModel}
        message={message}
        error={latest.error}
        startedAt={latest.startedAt ?? latest.createdAt}
        settledAt={latest.finishedAt ?? latest.createdAt}
        requests={embedded.requests}
        intent={intent}
        onOpen={handleOpen}
        onOpenDiff={onOpenDiff}
        onPinnedChange={onPinnedChange}
        onClear={onClear}
        onRestore={onRestore}
      />
    );
  }

  if (foldedCleared && cleared) {
    return (
      <MessageScrollerItem
        className={cn(
          "topic-thread is-cleared",
          selected && "is-selected",
          revealed && "is-revealed",
        )}
        data-session-id={session.id}
        data-status={latest.status}
        data-cleared="true"
      >
        <div className="topic-cleared-compact">
          <button
            type="button"
            className="topic-open topic-cleared-open"
            aria-label={t("chat.openTopic", { title })}
            aria-expanded={selected}
            onClick={handleOpen}
            {...intent}
          >
            <span className="topic-cleared-badge">
              {t("chat.topicStatus.cleared")}
            </span>
            {summary?.chatSource && (
              <span className="topic-cleared-chat" title={summary.chatSource.title}>
                {summary.chatSource.title}
              </span>
            )}
            <span className="topic-cleared-title">{title}</span>
          </button>
          <span className="topic-cleared-meta tabular-nums">
            {props.replyCount > 0 && (
              <span>
                {t("chat.topicRepliesCount", { count: props.replyCount })}
              </span>
            )}
            {diff && (
              <span className="font-mono">
                +{diff.additions} -{diff.deletions}
              </span>
            )}
            {onRestore && (
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={t("agents.restoreConversation")}
                title={t("agents.restoreConversation")}
                onClick={() => onRestore(session.id, title)}
              >
                <RotateCcw />
              </Button>
            )}
            {onExpand && (
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                className="topic-expand"
                aria-label={t("chat.expandTopic")}
                title={t("chat.expandTopic")}
                onClick={handleExpand}
                {...intent}
              >
                <Maximize2 />
              </Button>
            )}
          </span>
        </div>
      </MessageScrollerItem>
    );
  }

  const renderStatusCue = () => {
    if (!summary) return null;
    switch (summary.lifecycle) {
      case "running":
        return (
          <span className="topic-status-cue is-running">
            <LoaderCircle
              className="size-3 animate-spin motion-reduce:animate-none"
              aria-hidden="true"
            />
            <span>
              {latest.pauseRequested
                ? t("chat.pausingReply")
                : t("chat.topicStatus.running")}
            </span>
          </span>
        );
      case "waiting_user":
        return (
          <span className="topic-status-cue is-attention">
            <span className="topic-status-dot is-attention" aria-hidden="true" />
            <span>
              {summary.pendingCount > 0
                ? t("chat.topicStatus.waitingCount", {
                    count: summary.pendingCount,
                  })
                : t("chat.topicStatus.waiting")}
            </span>
          </span>
        );
      case "queued":
        return (
          <span className="topic-status-cue is-muted">
            <Clock className="size-3" aria-hidden="true" />
            <span>{t("chat.topicStatus.queued")}</span>
          </span>
        );
      case "failed":
        return (
          <span className="topic-status-cue is-danger">
            <CircleX className="size-3" aria-hidden="true" />
            <span>{t("chat.topicStatus.failed")}</span>
          </span>
        );
      case "paused":
        return (
          <span className="topic-status-cue is-attention">
            <CirclePause className="size-3" aria-hidden="true" />
            <span>{t("status.paused")}</span>
          </span>
        );
      case "interrupted":
        return (
          <span className="topic-status-cue is-muted">
            <Square className="size-2.5" aria-hidden="true" />
            <span>{t("status.interrupted")}</span>
          </span>
        );
      case "cleared":
        return (
          <span className="topic-status-cue is-muted">
            <CircleCheck className="size-3" aria-hidden="true" />
            <span>{t("chat.topicStatus.cleared")}</span>
          </span>
        );
      case "unread":
        return (
          <span className="topic-status-cue is-unread">
            <span className="topic-unread-dot" aria-hidden="true" />
            <span>{t("chat.topicStatus.unread")}</span>
          </span>
        );
      case "draft":
        return (
          <span className="topic-status-cue is-muted">
            <PencilLine className="size-3" aria-hidden="true" />
            <span>{t("chat.topicStatus.draft")}</span>
          </span>
        );
      case "quiet":
        return (
          <span className="topic-status-cue is-muted">
            <Moon className="size-3" aria-hidden="true" />
            <span>{t("chat.topicStatus.quiet")}</span>
          </span>
        );
      case "active":
        return null;
    }
  };

  const statusCue = renderStatusCue();
  const hasMetaTags = Boolean(
    summary?.chatSource ||
      session.workingCopyName ||
      diff ||
      session.opening?.autoCreated ||
      topicModel ||
      (session.taskId && onLocateTask) ||
      summary?.linkedNotes.length ||
      session.evidences?.length,
  );
  const hasRelations = Boolean(
    summary &&
      (summary.handoff ||
        summary.blocks.length > 0 ||
        summary.outgoingDelegations.length > 0 ||
        summary.relatedRefs.length > 0),
  );
  const showLegacyRunStatus =
    !summary &&
    latest.status !== "completed" &&
    !(latest.status === "queued" && latest.waitingOn?.length);

  return (
    <MessageScrollerItem
      className={cn(
        "topic-thread",
        selected && "is-selected",
        pinned && "is-pinned",
        cleared && "is-cleared",
        isWaiting && "is-waiting",
        isFailed && "is-failed",
        revealed && "is-revealed",
      )}
      data-session-id={session.id}
      data-status={latest.status}
      data-cleared={cleared || undefined}
      data-quiet={summary?.quiet || undefined}
    >
      {(channelSource || root.channel || delegationOriginLabel) && (
        <p className="text-right text-xs text-muted-foreground">
          {channelSource ||
            (root.channel ? t("channels.fromChannel") : delegationOriginLabel)}
        </p>
      )}
      <UserMessage
        sessionId={session.id}
        message={root}
        archived={agent.archived}
        onQuote={handleQuote}
        onForward={onForward}
        onEdit={
          !agent.archived &&
          canEditSentMessage(root) &&
          !activeRuns.some(
            (run) => run.sessionId === session.id && active(run.status),
          )
            ? handleEditRoot
            : undefined
        }
        footerActions={pinFooterAction}
      >
        {hasMetaTags && (
          <div className="topic-meta-line">
            {summary?.chatSource &&
              (onOpenChat && !summary.chatSource.isCurrent ? (
                <button
                  type="button"
                  className="topic-meta-tag is-interactive"
                  title={t("chat.topicSwitchToChat", {
                    title: summary.chatSource.title,
                  })}
                  onClick={() =>
                    onOpenChat(
                      summary.chatSource!.id,
                      summary.chatSource!.title,
                    )
                  }
                >
                  <ChatSourceIcon
                    badge={summary.chatSource.badge}
                    size={12}
                    className="shrink-0 opacity-75"
                  />
                  <span className="max-w-32 truncate">
                    {summary.chatSource.title}
                  </span>
                </button>
              ) : (
                <span className="topic-meta-tag">
                  <ChatSourceIcon
                    badge={summary.chatSource.badge}
                    size={12}
                    className="shrink-0 opacity-75"
                  />
                  <span className="max-w-32 truncate">
                    {summary.chatSource.title}
                  </span>
                </span>
              ))}
            {session.workingCopyName && (
              <span
                className="topic-meta-tag"
                title={session.workingCopyName}
              >
                <GitBranch className="size-3 shrink-0" aria-hidden="true" />
                <span className="max-w-36 truncate">
                  {session.workingCopyName}
                </span>
              </span>
            )}
            {diff &&
              (onOpenDiff ? (
                <button
                  type="button"
                  className="topic-meta-tag is-interactive"
                  title={t("chat.topicOpenDiff")}
                  onClick={() => onOpenDiff(session.id)}
                >
                  <span className="topic-meta-diff-counts">
                    <span className="text-(--diff-added)">
                      +{diff.additions}
                    </span>
                    <span className="text-(--diff-removed)">
                      −{diff.deletions}
                    </span>
                  </span>
                  <span className="topic-meta-diff-files">
                    {t("chat.topicDiffFiles", { count: diff.files })}
                  </span>
                </button>
              ) : (
                <span className="topic-meta-tag">
                  <span className="topic-meta-diff-counts">
                    <span className="text-(--diff-added)">
                      +{diff.additions}
                    </span>
                    <span className="text-(--diff-removed)">
                      −{diff.deletions}
                    </span>
                  </span>
                  <span className="topic-meta-diff-files">
                    {t("chat.topicDiffFiles", { count: diff.files })}
                  </span>
                </span>
              ))}
            {session.opening?.autoCreated && (
              <span className="topic-meta-tag">
                {t("context.autoTopicBadge")}
              </span>
            )}
            {topicModel && (
              <span className="topic-meta-tag max-w-36 truncate" title={topicModel}>
                {topicModel}
              </span>
            )}
            {session.taskId && onLocateTask && (
              <button
                type="button"
                className="topic-meta-tag is-interactive"
                onClick={() => onLocateTask(session.taskId!)}
              >
                <SquareKanban className="size-3 shrink-0" aria-hidden="true" />
                <span>{t("chat.topicLinkedTask")}</span>
              </button>
            )}
            {summary?.linkedNotes.slice(0, 2).map((note) => (
              <button
                key={note.id}
                type="button"
                className="topic-meta-tag is-interactive"
                title={t("tasks.openLinkedNote", { title: note.title })}
                onClick={() =>
                  void composer?.openReference?.(
                    { kind: "note", id: note.id, name: note.title, path: "" },
                    {},
                  )
                }
              >
                <NotebookPen className="size-3 shrink-0" aria-hidden="true" />
                <span className="max-w-28 truncate">{note.title}</span>
              </button>
            ))}
            <SessionEvidencePills
              evidences={session.evidences}
              sessionId={session.id}
              chatId={session.chatId}
              maxVisible={3}
              compact
              readOnly={agent.archived}
              onFillPrompt={
                composer?.fillText
                  ? (text) => {
                      handleOpen();
                      composer.fillText?.(session.id, text);
                    }
                  : undefined
              }
              onOpenPath={
                composer?.openFileReference
                  ? (path) =>
                      void composer.openFileReference?.(
                        {
                          kind: "file",
                          id: path,
                          name: path.split("/").at(-1) ?? path,
                          path,
                        },
                        { sessionId: session.id },
                      )
                  : undefined
              }
            />
          </div>
        )}
        {hasRelations && summary && (
          <div className="topic-rel-line">
            {summary.handoff && (
              <button
                type="button"
                className="topic-rel-link"
                onClick={() => {
                  const h = summary.handoff!;
                  if (h.sameChat && h.kind === "topic" && onRevealTopic) {
                    onRevealTopic(h.sessionId);
                  } else if (onOpenRun) {
                    onOpenRun(
                      {
                        chatId: session.chatId,
                        sessionId: h.sessionId,
                        runId: h.runId ?? "",
                        agentId: session.agentId,
                        topic: h.kind === "topic",
                      },
                      h.title || t("chat.topic"),
                    );
                  }
                }}
              >
                <GitFork className="size-3 shrink-0" aria-hidden="true" />
                <span className="topic-rel-text">
                  {t("context.handoffFrom", {
                    title:
                      summary.handoff.title ||
                      (summary.handoff.kind === "topic"
                        ? t("chat.topic")
                        : t("workspace.chat")),
                  })}
                </span>
              </button>
            )}
            {summary.blocks.map((target) => (
              <button
                key={target.sessionId}
                type="button"
                className="topic-rel-link"
                onClick={() => onRevealTopic?.(target.sessionId)}
              >
                <ArrowRight className="size-3 shrink-0" aria-hidden="true" />
                <span className="topic-rel-text">
                  {t("chat.topicBlocksDownstream", { title: target.title })}
                </span>
              </button>
            ))}
            {summary.outgoingDelegations.slice(0, 2).map((item) => {
              const targetAgent = !item.deviceId
                ? agents?.find((candidate) => candidate.id === item.agentId)
                : undefined;
              const targetName =
                targetAgent?.name ||
                item.agentName ||
                t("chat.delegationAgent");
              const delegRunning = isWorking(item.status);
              const delegStatus = t(`status.${item.status}`, {
                defaultValue: item.status,
              });
              return (
                <button
                  key={item.delegationId || item.remoteRowId || item.runId}
                  type="button"
                  className="topic-rel-link"
                  title={`${targetName} · ${item.title} (${delegStatus})`}
                  onClick={() => {
                    if (onOpenRun && !item.deviceId) {
                      onOpenRun(item, item.title || targetName, {
                        sideBySide: true,
                        sourceSessionId: session.id,
                      });
                    } else {
                      handleOpen();
                    }
                  }}
                >
                  <CornerDownRight
                    className="size-3 shrink-0"
                    aria-hidden="true"
                  />
                  {targetAgent && (
                    <span className="topic-rel-avatar">
                      <AgentAvatar agent={targetAgent} size="xs" />
                    </span>
                  )}
                  <span className="topic-rel-text">
                    {t("chat.topicDelegatedTo", {
                      agent: targetName,
                      title: item.title || delegStatus,
                    })}
                  </span>
                  {delegRunning ? (
                    <LoaderCircle
                      className="size-2.5 shrink-0 animate-spin text-foreground motion-reduce:animate-none"
                      aria-hidden="true"
                    />
                  ) : (
                    <span className="shrink-0 text-[11px] opacity-75">
                      · {delegStatus}
                    </span>
                  )}
                </button>
              );
            })}
            {summary.relatedRefs.slice(0, 3).map((ref) => (
              <button
                key={`${ref.kind}:${ref.id}`}
                type="button"
                className="topic-rel-link is-ref"
                title={ref.description ? `${ref.name} · ${ref.description}` : ref.name}
                onClick={() => {
                  if (ref.kind === "topic" && ref.id && onRevealTopic?.(ref.id)) {
                    return;
                  }
                  void composer?.openReference?.(ref, {});
                }}
              >
                <Link2 className="size-3 shrink-0" aria-hidden="true" />
                <span className="topic-rel-text">@{ref.name}</span>
              </button>
            ))}
          </div>
        )}
        <Separator />
        {preview.items.length > 0 && (
          <button
            className="topic-open"
            aria-label={t("chat.openTopic", { title })}
            aria-expanded={selected}
            aria-controls={
              selected
                ? `panel-${encodeURIComponent(`topic:${session.id}`)}`
                : undefined
            }
            onClick={handleOpen}
            {...intent}
          >
            {preview.hasEarlier && (
              <span className="topic-preview-earlier">
                <span className="topic-preview-earlier-rail" aria-hidden="true">
                  <EllipsisVertical size={13} />
                </span>
                <span className="topic-preview-earlier-label">
                  {preview.hiddenCount !== undefined
                    ? t("chat.viewEarlierRepliesCount", {
                        count: preview.hiddenCount,
                      })
                    : t("chat.viewEarlierReplies")}
                  <ChevronRight size={12} aria-hidden="true" />
                </span>
              </span>
            )}
            <ItemGroup className="topic-previews">
              {preview.items.map((message) => (
                <Item
                  size="xs"
                  className="topic-preview flex-nowrap items-start border-0 p-0"
                  key={message.id}
                >
                  <ItemMedia className="topic-preview-media">
                    {message.user ? (
                      <TopicUserAvatar />
                    ) : (
                      <AgentAvatar agent={agent} size="sm" />
                    )}
                  </ItemMedia>
                  <ItemContent className="min-w-0">
                    <span className="topic-preview-body">
                      {!message.user && (
                        <span className="topic-preview-author">
                          {agent.name}
                        </span>
                      )}
                      <span className="topic-preview-text">{message.text}</span>
                    </span>
                  </ItemContent>
                </Item>
              ))}
            </ItemGroup>
          </button>
        )}
        {latest.status === "queued" && latest.waitingOn?.length ? (
          <WaitingDependencies
            run={latest}
            compact
            disabled={agent.archived}
            onEdit={!agent.archived ? handleEdit : undefined}
            onOpenRun={onOpenRun}
          />
        ) : null}
        {query.error && (
          <ErrorNotice error={query.error} retry={() => void query.refetch()} />
        )}
        <div className="topic-actions">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="topic-reply-button"
            onClick={handleOpen}
            {...intent}
          >
            <MessageCircle data-icon="inline-start" />
            {t("chat.replyAction")}
          </Button>
          {statusCue}
          {summary?.unread && summary.lifecycle !== "unread" && (
            <span
              className="topic-unread-dot"
              title={t("chat.topicStatus.unread")}
              aria-label={t("chat.topicStatus.unread")}
            />
          )}
          {showLegacyRunStatus && (
            <RunStatus
              status={latest.status}
              label={latest.pauseRequested ? t("chat.pausingReply") : undefined}
              iconOnly={isWorking(latest.status)}
            />
          )}
          {summary?.canClear && onClear && !agent.archived && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="topic-clear-action"
              title={t("agents.clearFromActivity")}
              onClick={() =>
                onClear(session.id, summary.unreadSequence, title)
              }
            >
              <Check data-icon="inline-start" />
              {t("chat.topicAction.clear")}
            </Button>
          )}
          {cleared && onRestore && !agent.archived && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="topic-restore-action"
              title={t("agents.restoreConversation")}
              onClick={() => onRestore(session.id, title)}
            >
              <RotateCcw data-icon="inline-start" />
              {t("chat.topicAction.restore")}
            </Button>
          )}
          {channelDelivery && (
            <span
              role="status"
              className={cn(
                "text-xs",
                channelDelivery.status === "failed"
                  ? "text-destructive"
                  : channelDelivery.status === "unknown"
                    ? "text-(--status-attention)"
                    : "text-muted-foreground",
              )}
            >
              {t(`channels.reply.${channelDelivery.status}`)}
            </span>
          )}
          {!agent.archived &&
            !latest.channel &&
            !latest.superseded &&
            canRecoverRun(latest.status) && (
              <RunRecoveryButton
                key={latest.id}
                run={latest}
                session={session}
                variant="ghost"
                size="sm"
                className="topic-recovery-action"
              />
            )}
          {(pinned || onExpand) && (
            <div className="topic-actions-end">
              {pinned && (
                <span
                  className="topic-meta-icon"
                  title={t("chat.pinTopic")}
                  aria-hidden="true"
                >
                  <Pin className="size-3 fill-current" />
                </span>
              )}
              {onExpand && (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  className="topic-expand"
                  aria-label={t("chat.expandTopic")}
                  title={t("chat.expandTopic")}
                  onClick={handleExpand}
                  {...intent}
                >
                  <Maximize2 className="size-3" />
                </Button>
              )}
            </div>
          )}
        </div>
      </UserMessage>
    </MessageScrollerItem>
  );
});

export type TopicConversationProps = {
  composerOverride?: ComponentProps<typeof Composer>;
  newTopicToggle?: TopicLauncherToggle;
  topicZoom?: TopicZoom;
  positions: MessagePositions;
  chatId?: string;
  sessionId: string;
  agent: Agent;
  onForward: (message: MessageQuote) => void;
  onOpenFile: OpenChatFile;
  onOpenTool: (
    kind: "files" | "diff" | "terminal",
    sessionId: string,
    agentId: string,
  ) => void;
  onOpenRun: OpenRun;
  onOpenAgent: (id: string) => void;
  onOpenAutomation?: (id: string) => void;
  onOpenTopic?: (topic: SessionView) => void;
  onOpenSiblingTopic?: (sessionId: string) => void;
  onCollapseTopic?: () => void;
  onLocate?: (session: Session) => void;
  onLocateTask?: (taskId: string) => void;
  onLocateChannel?: (channel: string) => void;
  focus: boolean | number;
  onFocused?: (key?: number) => void;
  revealKey?: number;
  revealRun?: string;
  revealHighlight?: ClipHighlight;
  onRevealed?: (key?: number) => void;
  visible: boolean;
  enabled: boolean;
  focusedPane?: boolean;
  findRequestKey?: number;
  onFindHandled?: (key: number) => void;
  lastReadCursor?: number;
  unreadSequence?: number;
  onRead: (sessionId: string, cursor: number) => void;
};

const cornerEase = [0.22, 1, 0.36, 1] as const;

function TopicCornerButton({
  icon,
  label,
  className,
  visible = true,
  onClick,
  onPointerEnter,
  onPointerLeave,
  onPointerCancel,
  onFocus,
  onBlur,
  ...props
}: {
  icon: ReactNode;
  label: string;
  className?: string;
  visible?: boolean;
} & Omit<ComponentProps<"button">, "children">) {
  const reduceMotion = usePrefersReducedMotion();
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  useEffect(() => {
    if (!visible) {
      setHovered(false);
      setFocused(false);
    }
  }, [visible]);
  const expanded = hovered || focused;
  return (
    <Button
      type="button"
      variant="ghost"
      size="sm"
      {...props}
      className={cn("topic-corner-action", className)}
      data-expanded={expanded || undefined}
      aria-label={props["aria-label"] ?? label}
      onPointerEnter={(event) => {
        if (event.pointerType !== "touch") setHovered(true);
        onPointerEnter?.(event);
      }}
      onPointerLeave={(event) => {
        setHovered(false);
        onPointerLeave?.(event);
      }}
      onPointerCancel={(event) => {
        setHovered(false);
        onPointerCancel?.(event);
      }}
      onFocus={(event) => {
        if (event.currentTarget.matches(":focus-visible")) setFocused(true);
        onFocus?.(event);
      }}
      onBlur={(event) => {
        setFocused(false);
        onBlur?.(event);
      }}
      onClick={(event) => {
        setHovered(false);
        setFocused(false);
        onClick?.(event);
      }}
    >
      <span className="topic-corner-action-icon" aria-hidden="true">
        {icon}
      </span>
      <AnimatePresence initial={false}>
        {expanded && (
          <motion.span
            key="label"
            className="topic-corner-action-label"
            aria-hidden="true"
            initial={reduceMotion ? false : { width: 0, opacity: 0 }}
            animate={{ width: "auto", opacity: 1 }}
            exit={reduceMotion ? { opacity: 0 } : { width: 0, opacity: 0 }}
            transition={
              reduceMotion
                ? { duration: 0 }
                : {
                    width: { duration: 0.18, ease: cornerEase },
                    opacity: { duration: 0.12, ease: "easeOut" },
                  }
            }
          >
            <motion.span
              className="topic-corner-action-text"
              initial={reduceMotion ? false : { x: -4 }}
              animate={{ x: 0 }}
              exit={reduceMotion ? undefined : { x: -4 }}
              transition={
                reduceMotion
                  ? { duration: 0 }
                  : { duration: 0.18, ease: cornerEase }
              }
            >
              {label}
            </motion.span>
          </motion.span>
        )}
      </AnimatePresence>
    </Button>
  );
}

export const TopicConversation = memo(function TopicConversation(
  props: TopicConversationProps,
) {
  const { t } = useTranslation();
  const savedAnchorFor = (sessionId: string) => {
    const saved = props.positions.get(`topic:${sessionId}`);
    return isSavedMessagePositionFresh(saved, {
      activitySequence: props.unreadSequence ?? 0,
    })
      ? saved?.anchor
      : undefined;
  };
  const [anchorState, setAnchorState] = useState<{
    sessionId: string;
    anchor?: string;
  }>(() => ({
    sessionId: props.sessionId,
    anchor: savedAnchorFor(props.sessionId),
  }));
  const anchor =
    anchorState.sessionId === props.sessionId
      ? anchorState.anchor
      : savedAnchorFor(props.sessionId);
  const setAnchor = useCallback(
    (next?: string) =>
      setAnchorState({ sessionId: props.sessionId, anchor: next }),
    [props.sessionId],
  );
  // Kick off topicHistoryQuery before sessionQuery so peerTransport coalesces
  // the session metadata request with the in-flight /runs fetch (1 RTT instead of 2).
  const history = useInfiniteQuery({
    ...topicHistoryQuery(props.sessionId, anchor),
    enabled: props.enabled,
    subscribed: props.enabled,
    placeholderData: (prev, prevQuery) =>
      prevQuery?.queryKey[0] === "session" &&
      prevQuery?.queryKey[1] === props.sessionId
        ? prev
        : undefined,
  });
  const view = useQuery({
    ...sessionQuery(props.sessionId),
    enabled: props.enabled,
    subscribed: props.enabled,
  });
  useQuery({
    ...chatDelegationsQuery(props.chatId ?? ""),
    enabled: props.enabled && Boolean(props.chatId),
    subscribed: false,
  });
  const errorPanelRef = useRef<HTMLElement>(null);
  useConversationContentReady(
    errorPanelRef,
    props.enabled && !view.data && Boolean(view.error),
  );
  if (!view.data)
    return (
      <section
        ref={errorPanelRef}
        className="topic-conversation"
        aria-label={t("chat.topic")}
      >
        <div className="topic-timeline-wrap">
          {props.onCollapseTopic && (
            <div className="topic-floating-actions">
              <TopicCornerButton
                icon={<Minimize2 />}
                label={t("chat.collapseTopic")}
                className="topic-collapse"
                visible={props.visible}
                onClick={props.onCollapseTopic}
              />
            </div>
          )}
          <div className="min-h-0 flex-1">
            {view.error ? (
              <ErrorNotice
                error={view.error}
                retry={() => void view.refetch()}
              />
            ) : (
              <Loading />
            )}
          </div>
        </div>
      </section>
    );
  return (
    <MessageScrollerProvider
      active={props.enabled}
      historyId={`topic:${props.sessionId}`}
      positions={props.positions}
    >
      <ImagePreviewProvider>
        <TopicConversationContent
          {...props}
          {...view.data}
          query={history}
          anchor={anchor}
          setAnchor={setAnchor}
        />
      </ImagePreviewProvider>
    </MessageScrollerProvider>
  );
});

type TopicTimelineRow =
  | Run
  | TopicSource
  | { opening: TopicOpening }
  | {
      inheritedTruncated: {
        shown: number;
        total: number;
        handoff: SessionHandoff;
      };
    }
  | { inheritedRun: Run }
  | {
      forkBoundary: {
        handoff: SessionHandoff;
        shownCount?: number;
        loading: boolean;
        error?: Error | null;
      };
    };

const topicMessageId = (row: TopicTimelineRow) =>
  "inheritedTruncated" in row
    ? "topic-inherited-truncated"
    : "inheritedRun" in row
      ? `inherited:${row.inheritedRun.id}`
      : "forkBoundary" in row
        ? "topic-fork-boundary"
        : "opening" in row
          ? "topic-opening"
          : "message" in row
            ? row.message.id
            : row.id;

// Keep the mounted row through send confirmation, but address it by the run ID.
const topicRowKey = (row: TopicTimelineRow) =>
  "id" in row ? runSendKey(row) : topicMessageId(row);

function TopicConversationContent({
  query,
  anchor,
  setAnchor,
  onForward,
  onOpenFile,
  onOpenTool,
  onOpenRun,
  onOpenAgent,
  onOpenAutomation,
  onOpenTopic,
  onOpenSiblingTopic,
  onCollapseTopic,
  onLocate,
  onLocateTask,
  onLocateChannel,
  focus,
  onFocused,
  revealKey,
  revealRun,
  revealHighlight,
  onRevealed,
  visible,
  enabled,
  focusedPane,
  findRequestKey = 0,
  onFindHandled,
  lastReadCursor = 0,
  unreadSequence = 0,
  onRead,
  ...props
}: TopicConversationProps &
  SessionView & {
    query: UseInfiniteQueryResult<InfiniteData<SessionRuns>>;
    anchor?: string;
    setAnchor: (id?: string) => void;
  }) {
  const { t } = useTranslation();
  const host = useHost();
  const composer = useContext(ComposerContext);
  const preview = useImagePreview();
  const [topicSendSyncSeq, setTopicSendSyncSeq] = useState(0);
  const [topicDockRef, topicDockHeight] = useFloatingDockHeight<HTMLElement>(
    `${props.session.id}:${Boolean(props.composerOverride)}`,
    topicSendSyncSeq,
    "topic",
  );
  const { session, agent } = props;
  const handoffFrom = session.handoffFrom;
  const { data: overview } = useChatActivity(session.chatId, enabled, session.id);
  const parentChat = overview?.chat;
  const { data: channelSummaries } = useChannelSummaries(
    enabled && Boolean(parentChat?.channel || session.channel),
  );
  const effectiveChannel = session.channel?.channel ?? parentChat?.channel;
  const isFeishuBotChat = isReadOnlyBotChannel(
    effectiveChannel,
    channelSummaries,
  );
  const effectiveTaskId =
    session.taskId || (session.kind === "main" ? parentChat?.taskId : undefined);
  const stopFeishuRun = useMutation({
    mutationFn: (run: Run) => interruptReply(run, host.client),
    onError: (error) => toast.error(error.message),
  });
  const linkedNotes = useLinkedNotes(session.id, enabled);
  const selectHandoffSourceTitle = useCallback(
    (data: Overview) => {
      if (!handoffFrom) return "";
      if (handoffFrom.kind === "topic") {
        return (
          data.conversations.find((item) => item.id === handoffFrom.sessionId)
            ?.title ?? ""
        );
      }
      const parent = data.chats.find((item) => item.id === session.chatId);
      return parent ? displayChatTitle(parent, t) : "";
    },
    [handoffFrom, session.chatId, t],
  );
  const { data: handoffSourceTitle } = useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    enabled: enabled && Boolean(handoffFrom),
    subscribed: enabled && Boolean(handoffFrom),
    select: selectHandoffSourceTitle,
  });
  const { data: delegations } = useQuery({
    ...chatDelegationsQuery(session.chatId),
    enabled,
    subscribed: enabled,
  });
  const runs = useMemo(
    () =>
      mergeTopicRuns(
        session.id,
        query.hasNextPage ? undefined : props.root,
        query.data?.pages.flatMap((page) => page.runs) ?? [],
        query.hasPreviousPage ? [] : overview?.runs ?? [],
      ),
    [session.id, props.root, query.data?.pages, query.hasNextPage, query.hasPreviousPage, overview?.runs],
  );
  const inheritedQuery = useQuery({
    ...inheritedRunsQuery(session.id),
    enabled: enabled && Boolean(handoffFrom) && !query.hasNextPage,
    subscribed: enabled && Boolean(handoffFrom) && !query.hasNextPage,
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
      const inheritedRuns = inheritedQuery.data?.runs;
      if (sessionId === session.id) {
        const hasAllAncestors =
          !query.hasNextPage &&
          (!handoffFrom || (inheritedQuery.data && !inheritedQuery.data.truncated));
        const target = runs.find((item) => item.id === runId);
        if (hasAllAncestors && target) {
          const ownSettled = runs.filter(
            (item) =>
              !item.superseded &&
              isSettledHistoryStatus(item.status) &&
              item.sequence <= target.sequence,
          );
          candidates = [...(inheritedRuns ?? []), ...ownSettled];
        }
      } else if (inheritedRuns && !inheritedQuery.data?.truncated) {
        const idx = inheritedRuns.findIndex((item) => item.id === runId);
        if (idx >= 0) {
          candidates = inheritedRuns.slice(0, idx + 1);
        }
      }
      seedOrPrefetchInheritedRuns(host.client, topic, candidates);
      void host.client.invalidateQueries({
        queryKey: ["chat", session.chatId],
      });
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      if (onOpenTopic) {
        onOpenTopic(topic);
      } else if (onOpenSiblingTopic) {
        onOpenSiblingTopic(topic.session.id);
      }
    },
    onError: (error) => toast.error(error.message),
  });
  const handleForkRun = useEventCallback((sessionId: string, runId: string) => {
    forkFromRun.mutate({ sessionId, runId });
  });
  const hasWorkingCopyTools = Boolean(
    session.workingCopyId || session.comparison,
  );
  const gitRoots = useGitRoots(
    enabled && hasWorkingCopyTools ? agent.id : undefined,
    undefined,
    enabled && hasWorkingCopyTools ? session.id : undefined,
  );
  const cwd = session.roots.find(
    (root) => root.id === session.primaryRootId,
  )?.path;
  const readCursor =
    query.isSuccess && !query.isPlaceholderData && !query.hasPreviousPage
      ? query.data.pages[0]?.cursor
      : undefined;
  const latestRun = query.isPlaceholderData || query.hasPreviousPage ? undefined : runs.at(-1);
  const effectiveReadCursor = resolveVisibleReadCursor({
    pageCursor: readCursor,
    conversationUnreadSequence: unreadSequence,
    latestRun,
  });
  const acknowledgeTopic = useCallback(() => {
    if (effectiveReadCursor !== undefined) {
      onRead(session.id, Math.min(unreadSequence, effectiveReadCursor));
    }
  }, [session.id, effectiveReadCursor, unreadSequence, onRead]);
  const [timelineScrolled, setTimelineScrolled] = useState(false);
  useEffect(() => {
    setTimelineScrolled(false);
  }, [session.id]);
  const rows = useMemo<TopicTimelineRow[]>(() => {
    if (query.hasNextPage) return runs;
    const head: TopicTimelineRow[] = [];
    if (handoffFrom) {
      const inheritedRuns = inheritedQuery.data?.runs ?? [];
      if (inheritedQuery.data?.truncated) {
        head.push({
          inheritedTruncated: {
            shown: inheritedRuns.length,
            total: inheritedQuery.data.total,
            handoff: handoffFrom,
          },
        });
      }
      for (const inheritedRun of inheritedRuns) {
        head.push({ inheritedRun });
      }
      head.push({
        forkBoundary: {
          handoff: handoffFrom,
          shownCount: inheritedQuery.data ? inheritedRuns.length : undefined,
          loading: inheritedQuery.isPending && !inheritedQuery.data,
          error: inheritedQuery.error,
        },
      });
    }
    if (props.source) head.push(props.source);
    if (session.opening?.brief.trim()) head.push({ opening: session.opening });
    return head.length > 0 ? [...head, ...runs] : runs;
  }, [
    handoffFrom,
    inheritedQuery.data,
    inheritedQuery.isPending,
    inheritedQuery.error,
    props.source,
    session.opening,
    query.hasNextPage,
    runs,
  ]);
  const topicQuestions = useMemo(
    () => selectSessionQuestions(overview?.requests, session.id, runs),
    [overview?.requests, session.id, runs],
  );
  const requestsByRun = useMemo(() => {
    const map = new Map<string, Request[]>();
    for (const req of overview?.requests ?? []) {
      const list = map.get(req.runId);
      if (list) list.push(req);
      else map.set(req.runId, [req]);
    }
    return map;
  }, [overview?.requests]);
  const emptyTopicQuestionIds = useRef<ReadonlySet<string>>(new Set());
  const prevResolvedQuestionsRef = useRef<{
    requests: readonly (readonly Request[] | undefined)[];
    map: Map<string, Request[]>;
  } | null>(null);
  const resolvedQuestionsByRun = useMemo(() => {
    const pages = query.data?.pages;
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
  }, [query.data?.pages]);
  const prevResolvedApprovalsRef = useRef<{
    requests: readonly (readonly Request[] | undefined)[];
    map: Map<string, Request[]>;
  } | null>(null);
  const resolvedApprovalsByRun = useMemo(() => {
    if (!host.isRemote) return undefined;
    const pages = query.data?.pages;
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
  }, [host.isRemote, query.data?.pages]);
  const prevDockedTopicIdsRef = useRef<ReadonlySet<string>>(
    emptyTopicQuestionIds.current,
  );
  const dockedTopicQuestionIds = useMemo(() => {
    if (topicQuestions.length === 0) {
      prevDockedTopicIdsRef.current = emptyTopicQuestionIds.current;
      return emptyTopicQuestionIds.current;
    }
    const prev = prevDockedTopicIdsRef.current;
    if (
      prev.size === topicQuestions.length &&
      topicQuestions.every((request) => prev.has(request.id))
    ) {
      return prev;
    }
    const next = new Set(topicQuestions.map((request) => request.id));
    prevDockedTopicIdsRef.current = next;
    return next;
  }, [topicQuestions]);
  const quote = composer?.quote;
  const edit = composer?.edit;
  const onQuote = useCallback(
    (message: MessageQuote) => quote?.(session.id, message),
    [session.id, quote],
  );
  const onEdit = useCallback(
    (run: Run) => edit?.(session.id, run),
    [session.id, edit],
  );
  const activeRun = overview?.runs.find(
    (run) => run.sessionId === session.id && active(run.status),
  );
  const latestChangeRunId = useMemo(
    () => (query.hasPreviousPage ? undefined : findLatestChangeRunId(runs)),
    [query.hasPreviousPage, runs],
  );
  const pausedRun = overview?.runs.find(
    (run) => run.sessionId === session.id && run.status === "paused",
  );
  const resumableRun =
    pausedRun ??
    (!activeRun && latestRun && canContinueRun(latestRun, session)
      ? latestRun
      : undefined);
  const panel = useRef<HTMLElement>(null);
  const waitingForHistory =
    !query.data ||
    (Boolean(handoffFrom) && !query.hasNextPage && runs.length === 0 &&
      inheritedQuery.isPending && !inheritedQuery.data);
  useConversationContentReady(
    panel,
    enabled && Boolean(overview && (!waitingForHistory || query.error)),
  );
  const findScope = useMemo(
    () => ({ kind: "topic" as const, sessionId: session.id }),
    [session.id],
  );
  const loadedOrder = useMemo(() => rows.map(topicMessageId), [rows]);
  const computeLocalHits = useCallback(
    (q: string): FindEntryHit[] => {
      const out: FindEntryHit[] = [];
      for (const row of rows) {
        if ("inheritedTruncated" in row || "forkBoundary" in row) {
          continue;
        }
        if ("inheritedRun" in row) {
          const count = countLocalRunMatches(row.inheritedRun, q);
          if (count > 0) {
            out.push({
              entryId: topicMessageId(row),
              anchorId: props.root?.id,
              count,
            });
          }
          continue;
        }
        if ("opening" in row) {
          const needle = q.trim().toLowerCase();
          if (needle) {
            const hay = row.opening.brief.toLowerCase();
            let count = 0;
            let pos = 0;
            while ((pos = hay.indexOf(needle, pos)) !== -1) {
              count++;
              pos += needle.length;
            }
            if (count > 0) {
              out.push({
                entryId: "topic-opening",
                anchorId: props.root?.id,
                count,
              });
            }
          }
        } else if ("message" in row) {
          const count = countLocalTopicSourceMatches(row, q);
          if (count > 0) {
            out.push({
              entryId: row.message.id,
              anchorId: props.root?.id,
              count,
            });
          }
        } else {
          const count = countLocalRunMatches(row, q);
          if (count > 0) out.push({ entryId: row.id, count });
        }
      }
      return out;
    },
    [rows, props.root?.id],
  );
  const find = useConversationFind({
    scope: findScope,
    active: enabled && visible && !preview.file,
    focused: focusedPane ?? (enabled && visible),
    findRequestKey,
    onFindHandled,
    loadedOrder,
    computeLocalHits,
    hasNewer: Boolean(query.hasPreviousPage),
    onNeedAnchor: setAnchor,
  });
  useUnreadStart({
    active: enabled,
    ready: !!overview && !!query.data,
    suppressed: !!revealRun || !!anchor || find.open,
    sessionKey: session.id,
    readCursor: lastReadCursor,
    unreadSequence,
    latestCursor: readCursor,
    oldestPagedRunId: query.data?.pages.at(-1)?.runs.at(-1)?.id,
    runs,
    view: query,
  });
  const topicManualUnreadSequence =
    overview?.conversations.find((item) => item.id === session.id)
      ?.manualUnreadSequence ?? 0;
  const mainConversation = overview?.conversations.find(
    (item) => item.chatId === session.chatId && item.kind === "main",
  );
  const mainUnreadSequence =
    mainConversation &&
    mainConversation.unreadSequence > (mainConversation.readSequence ?? 0)
      ? mainConversation.unreadSequence
      : 0;
  // Metadata alone can arrive while history is pending or has failed.
  // Only acknowledge a visit once this session's timeline can be shown.
  const topicEntryKey =
    visible &&
    enabled &&
    overview &&
    !waitingForHistory &&
    !query.isPlaceholderData
      ? session.id
      : "";
  const lastAcknowledgedTopicEntryRef = useRef("");
  const lastBidirectionalMainReadRef = useRef("");
  useEffect(() => {
    if (!topicEntryKey) {
      lastAcknowledgedTopicEntryRef.current = "";
      lastBidirectionalMainReadRef.current = "";
      return;
    }
    const isUnread =
      unreadSequence > lastReadCursor ||
      (topicManualUnreadSequence > 0 &&
        topicManualUnreadSequence >= unreadSequence);
    if (lastAcknowledgedTopicEntryRef.current !== topicEntryKey) {
      lastAcknowledgedTopicEntryRef.current = topicEntryKey;
      if (isUnread) {
        const ack = Math.max(unreadSequence, lastReadCursor, 1);
        onRead(session.id, ack);
        return;
      }
    }
    if (mainUnreadSequence > 0 && unreadSequence > 0) {
      const syncKey = `${session.id}:${mainUnreadSequence}`;
      if (lastBidirectionalMainReadRef.current !== syncKey) {
        lastBidirectionalMainReadRef.current = syncKey;
        onRead(session.id, Math.max(unreadSequence, lastReadCursor, 1));
      }
    }
  }, [
    topicEntryKey,
    session.id,
    unreadSequence,
    lastReadCursor,
    topicManualUnreadSequence,
    mainUnreadSequence,
    onRead,
  ]);
  useRevealEntry(
    panel,
    revealRun,
    enabled && !!overview && !!revealRun,
    query,
    onRevealed,
    visible,
    revealKey,
    "start",
    { anchor, target: revealRun, setAnchor },
    revealHighlight
      ? {
          highlight: revealHighlight,
          missingMessage: t("tasks.sourceMessageUnavailable"),
        }
      : undefined,
  );
  useFocusComposer(panel, find.open ? false : focus, onFocused);
  const { queuedRuns, pendingSteerRuns } = useMemo(() => {
    const result = partitionSessionQueuedRuns(
      overview?.runs,
      session.id,
      activeRun,
      props.root?.status === "queued" ? props.root.id : undefined,
    );
    return {
      queuedRuns: result.queuedRuns.length ? result.queuedRuns : emptyRuns,
      pendingSteerRuns: result.pendingSteerRuns.length
        ? result.pendingSteerRuns
        : emptyRuns,
    };
  }, [overview?.runs, session.id, activeRun, props.root?.status, props.root?.id]);
  const handleSent = useCallback(() => {
    const ack = Math.max(readCursor ?? 0, unreadSequence);
    if (ack > 0) onRead(session.id, ack);
    if (anchor) {
      const targetKey = topicHistoryQuery(session.id).queryKey;
      const anchoredData = query.isPlaceholderData ? undefined : query.data;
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
    setTopicSendSyncSeq((seq) => seq + 1);
  }, [anchor, host.client, onRead, query.data, query.isPlaceholderData, readCursor, session.id, setAnchor, unreadSequence]);
  const handleOpenHandoffTopic = useEventCallback((run: Run) => {
    if (onOpenSiblingTopic) onOpenSiblingTopic(run.sessionId);
    else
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
  });
  const channelOrigin =
    session.channel &&
    !isReadOnlyBotChannel(session.channel.channel, channelSummaries)
      ? session.channel
      : undefined;
  const channelNotice = channelOrigin
    ? [formatChannelOrigin(channelOrigin, t), t("personal.conversation")]
        .filter(Boolean)
        .join(" · ")
    : "";
  const cornerAction = onCollapseTopic ? (
    <TopicCornerButton
      icon={<Minimize2 />}
      label={t("chat.collapseTopic")}
      className="topic-collapse"
      visible={visible}
      onClick={onCollapseTopic}
    />
  ) : onLocate ? (
    <TopicCornerButton
      icon={<ArrowLeft />}
      label={t(
        effectiveTaskId
          ? "tasks.backToTask"
          : session.comparison
            ? "comparison.back"
            : "chat.locateTopic",
      )}
      visible={visible}
      onClick={() =>
        onLocate(
          effectiveTaskId && !session.taskId
            ? { ...session, taskId: effectiveTaskId }
            : session,
        )
      }
    />
  ) : null;
  const locateWorkItemAction =
    onCollapseTopic && effectiveTaskId && onLocateTask ? (
      <TopicCornerButton
        icon={<ListTodo />}
        label={t("tasks.topicRibbon.viewInWorks")}
        className="topic-corner-action-quiet"
        visible={visible}
        onClick={() => onLocateTask(effectiveTaskId)}
      />
    ) : null;
  const sessionWatches = useSessionWatches(session.id, enabled);
  const workItem = useTopicWorkItemState({
    session,
    agent,
    effectiveTaskId,
    latestRun,
    activeRun,
    enabled,
  });
  const handoffLabelTitle =
    handoffSourceTitle ||
    (handoffFrom?.kind === "topic" ? t("chat.topic") : t("workspace.chat"));
  const openHandoffOrigin = useEventCallback(() => {
    if (!handoffFrom) return;
    onOpenRun(
      {
        chatId: session.chatId,
        sessionId: handoffFrom.sessionId,
        runId: handoffFrom.upToRunId ?? "",
        agentId: session.agentId,
        topic: handoffFrom.kind === "topic",
      },
      handoffLabelTitle,
    );
  });
  const handleOpenHandoffOrigin = handoffFrom ? openHandoffOrigin : undefined;
  const retryInherited = useEventCallback(() => void inheritedQuery.refetch());
  const estimateTopicItemSize = useCallback((row: TopicTimelineRow) => {
    if ("inheritedTruncated" in row || "forkBoundary" in row) return 32;
    if ("inheritedRun" in row) return estimateRunHeight(row.inheritedRun);
    if ("opening" in row) return 200;
    if ("message" in row) return 320;
    return estimateRunHeight(row);
  }, []);
  const overviewAgents = overview?.agents;
  const overviewRequests = overview?.requests;
  const firstTopicRun = runs[0];
  const hasTopicForkHandler = Boolean(onOpenTopic || onOpenSiblingTopic);
  const renderTopicTimelineRow = useCallback(
    (run: TopicTimelineRow) => {
      if ("inheritedTruncated" in run) {
        return (
          <InheritedTruncatedBanner
            shown={run.inheritedTruncated.shown}
            total={run.inheritedTruncated.total}
            onOpenOrigin={handleOpenHandoffOrigin}
          />
        );
      }
      if ("forkBoundary" in run) {
        return (
          <ForkBoundaryDivider
            handoff={run.forkBoundary.handoff}
            shownCount={run.forkBoundary.shownCount}
            loading={run.forkBoundary.loading}
            error={run.forkBoundary.error}
            onRetry={retryInherited}
            onOpenOrigin={handleOpenHandoffOrigin}
          />
        );
      }
      if ("inheritedRun" in run) {
        return (
          <RunContent
            inherited
            showRuntimeHandoff={false}
            showChangeActions={false}
            canRecover={false}
            run={run.inheritedRun}
            agent={agent}
            session={session}
            onOpenFile={onOpenFile}
            agents={overviewAgents ?? []}
            delegatedRuns={delegations?.outgoing[run.inheritedRun.id]}
            onOpenRun={onOpenRun}
            onOpenAgent={onOpenAgent}
            requests={emptyRequests}
            allRequests={overviewRequests ?? emptyRequests}
            sessionBusy={!!activeRun}
            onQuote={onQuote}
            onForward={onForward}
            onFork={
              !agent.archived &&
              run.inheritedRun.status === "completed" &&
              !run.inheritedRun.superseded &&
              hasTopicForkHandler
                ? handleForkRun
                : undefined
            }
            forkingRunId={
              forkFromRun.isPending ? forkFromRun.variables?.runId : undefined
            }
          />
        );
      }
      if ("opening" in run) {
        return (
          <TopicOpeningContent
            opening={run.opening}
            session={session}
            onOpenFile={onOpenFile}
            onOpenRun={onOpenRun}
          />
        );
      }
      if ("message" in run) {
        return (
          <TopicSourceContent
            source={run}
            session={session}
            agent={agent}
            onOpenFile={onOpenFile}
            onQuote={onQuote}
            onForward={onForward}
          />
        );
      }
      return (
        <RunContent
          hideUserMessage={
            run.localDelegation &&
            session.opening?.autoCreated &&
            run.id === props.root?.id &&
            !query.hasNextPage &&
            run.input === session.opening.brief
          }
          showRuntimeHandoff={
            run !== firstTopicRun ||
            (!props.source &&
              !session.handoffFrom &&
              !session.opening?.brief.trim())
          }
          run={
            run.id === activeRun?.id
              ? withPendingSteers(run, pendingSteerRuns)
              : run
          }
          agent={agent}
          session={session}
          onOpenFile={onOpenFile}
          agents={overviewAgents ?? []}
          delegatedRuns={delegations?.outgoing[run.id]}
          onOpenRun={onOpenRun}
          onOpenAgent={onOpenAgent}
          requests={requestsByRun.get(run.id) ?? emptyRequests}
          allRequests={overviewRequests ?? emptyRequests}
          resolvedQuestions={resolvedQuestionsByRun.get(run.id)}
          resolvedApprovals={resolvedApprovalsByRun?.get(run.id)}
          dockedRequestIds={dockedTopicQuestionIds}
          sessionBusy={!!activeRun}
          showChangeActions={run.id === latestChangeRunId}
          canRecover={run.id === latestRun?.id}
          onQuote={onQuote}
          onForward={onForward}
          onEdit={onEdit}
          onFork={
            !agent.archived &&
            run.status === "completed" &&
            !run.superseded &&
            hasTopicForkHandler
              ? handleForkRun
              : undefined
          }
          forkingRunId={
            forkFromRun.isPending ? forkFromRun.variables?.runId : undefined
          }
        />
      );
    },
    [
      activeRun,
      agent,
      delegations?.outgoing,
      dockedTopicQuestionIds,
      firstTopicRun,
      forkFromRun.isPending,
      forkFromRun.variables?.runId,
      handleForkRun,
      handleOpenHandoffOrigin,
      hasTopicForkHandler,
      latestChangeRunId,
      latestRun?.id,
      onEdit,
      onForward,
      onOpenAgent,
      onOpenFile,
      onOpenRun,
      onQuote,
      overviewAgents,
      overviewRequests,
      pendingSteerRuns,
      props.root?.id,
      props.source,
      query.hasNextPage,
      requestsByRun,
      resolvedApprovalsByRun,
      resolvedQuestionsByRun,
      retryInherited,
      session,
    ],
  );
  if (!overview)
    return (
      <section
        ref={panel}
        className="topic-conversation"
        aria-label={t("chat.topic")}
      >
        <div className="topic-timeline-wrap">
          {cornerAction && (
            <div className="topic-floating-actions">{cornerAction}</div>
          )}
          <Loading />
        </div>
      </section>
    );
  const delegationSource =
    delegations?.sources?.[session.id] ??
    (session.kind === "main" ? delegations?.source : undefined);
  const delegationSender =
    delegationSource && !delegationSource.deviceId
      ? overview.agents.find((item) => item.id === delegationSource.agentId)
      : undefined;
  const evidences = session.evidences ?? [];
  const hasWatches = sessionWatches.length > 0;
  const hasToolbar = Boolean(
    handoffFrom ||
      session.workingCopyId ||
      session.comparison ||
      linkedNotes.length > 0,
  );
  const hasContextBar = hasToolbar || hasWatches;
  const hasLeftContextItems = Boolean(
    handoffFrom ||
      linkedNotes.length > 0 ||
      hasWatches ||
      evidences.length > 0,
  );
  const showBarQuietPin =
    hasContextBar && !agent.archived && evidences.length === 0;
  const showBarTopicActions = showBarQuietPin || workItem.canPromote;
  const hasRightContextItems = hasWorkingCopyTools || showBarTopicActions;
  const resolvedTopicTitle = topicTitle(session, props.root) || t("chat.topic");
  const handleLocateWorkItem = onLocate
    ? (issueId: string) => onLocate({ ...session, taskId: issueId })
    : onLocateTask;
  const handleFillEvidencePrompt = composer?.fillText
    ? (text: string) => composer.fillText?.(session.id, text)
    : undefined;
  const handleOpenEvidencePath = composer?.openFileReference
    ? (path: string) =>
        void composer.openFileReference?.(
          {
            kind: "file",
            id: path,
            name: path.split("/").at(-1) ?? path,
            path,
          },
          { sessionId: session.id },
        )
    : undefined;
  const tailRow = rows.at(-1);
  const tailContentSig =
    tailRow &&
    !("inheritedTruncated" in tailRow) &&
    !("inheritedRun" in tailRow) &&
    !("forkBoundary" in tailRow) &&
    !("opening" in tailRow) &&
    !("message" in tailRow)
      ? `${tailRow.id}:${tailRow.status}:${tailRow.finishedAt ?? ""}:${tailRow.items.length}:${tailRow.items.at(-1)?.status ?? ""}:${tailRow.items.at(-1)?.text.length ?? 0}`
      : "";
  const hasFloatingEvidences = !hasContextBar && evidences.length > 0;
  const showFloatingQuietPin =
    !hasContextBar && !agent.archived && evidences.length === 0;
  const showFloatingPromote = !hasContextBar && workItem.canPromote;
  const activeComposerKey = props.composerOverride
    ? props.composerOverride.reply
      ? props.composerOverride.session?.id
      : props.composerOverride.chatId
    : session.id;
  const activeComposerArchived = props.composerOverride
    ? Boolean(props.composerOverride.archived)
    : Boolean(agent.archived);
  return (
    <SubagentInspectorShell
      scopeKey={session.id}
      runs={runs}
      delegations={delegations}
      requests={overview.requests}
      chatId={session.chatId}
      sessionId={session.id}
      sourceSessionId={session.id}
      onOpenRun={onOpenRun}
    >
    <section
      ref={panel}
      className="topic-conversation"
      aria-label={t("chat.topic")}
      data-clip-host={host.id}
      data-clip-composer={
        !activeComposerArchived && activeComposerKey
          ? activeComposerKey
          : undefined
      }
    >
      {delegationSource && (
        <div className="flex shrink-0 items-center border-b px-3 py-1">
          {delegationSource.deviceId ? (
            <span className="inline-flex min-w-0 items-center gap-1.5 py-1 text-xs text-muted-foreground">
              <Monitor className="size-3.5 shrink-0" aria-hidden />
              <span className="truncate">
                {t("chat.delegatedFromRemote", {
                  device:
                    delegationSource.deviceName || delegationSource.deviceId,
                  agent:
                    delegationSource.agentName || t("chat.delegationAgent"),
                })}
              </span>
            </span>
          ) : (
            <Button
              variant="ghost"
              size="sm"
              className="min-w-0"
              onClick={() =>
                onOpenRun(delegationSource, delegationSource.title)
              }
            >
              <ArrowLeft data-icon="inline-start" />
              <span className="truncate">
                {delegationSender || delegationSource.agentName
                  ? t("chat.backToDelegationBy", {
                      agent:
                        delegationSender?.name ?? delegationSource.agentName,
                    })
                  : t("chat.backToDelegation")}
              </span>
            </Button>
          )}
        </div>
      )}
      {channelOrigin && (
        <div className="flex shrink-0 items-center justify-between gap-2 border-b px-3 py-1">
          <span
            className="min-w-0 truncate text-xs text-muted-foreground"
            title={channelNotice}
          >
            {channelNotice}
          </span>
          {onLocateChannel && (
            <Button
              variant="ghost"
              size="sm"
              onClick={() => onLocateChannel(channelOrigin.channel)}
            >
              {t("channels.settings")}
            </Button>
          )}
        </div>
      )}
      <TopicWorkItemRibbon
        session={session}
        agent={agent}
        state={workItem}
        onLocateWorkItem={handleLocateWorkItem}
      />
      {hasContextBar && (
        <div className="topic-context-bar">
          {hasLeftContextItems && (
            <div className="topic-context-capsules">
              {handoffFrom && handleOpenHandoffOrigin && (
                <Button
                  variant="ghost"
                  size="sm"
                  className="min-w-0 max-w-64 text-muted-foreground"
                  title={t("context.handoffFrom", {
                    title: handoffLabelTitle,
                  })}
                  onClick={handleOpenHandoffOrigin}
                >
                  <CornerUpLeft data-icon="inline-start" />
                  <span className="truncate">
                    {t("context.handoffFrom", { title: handoffLabelTitle })}
                  </span>
                </Button>
              )}
              <ConversationNoteLinks notes={linkedNotes} />
              <SessionWatchPills
                watches={sessionWatches}
                readOnly={agent.archived}
                onOpenAutomation={onOpenAutomation}
              />
              {evidences.length > 0 && (
                <>
                  <SessionEvidencePills
                    evidences={evidences}
                    sessionId={session.id}
                    chatId={session.chatId}
                    maxVisible={3}
                    readOnly={agent.archived}
                    onFillPrompt={handleFillEvidencePrompt}
                    onOpenPath={handleOpenEvidencePath}
                  />
                  {!agent.archived && (
                    <PinEvidencePopover
                      sessionId={session.id}
                      chatId={session.chatId}
                    />
                  )}
                </>
              )}
            </div>
          )}
          {hasRightContextItems && (
            <div className="topic-context-actions">
              {hasWorkingCopyTools && (
                <>
                  <span
                    className="max-w-48 truncate px-1 text-xs text-muted-foreground"
                    title={cwd}
                  >
                    {session.workingCopyName || cwd?.split(/[/\\]/).at(-1)}
                  </span>
                  {(["files", "diff", "terminal"] as const)
                    .filter(
                      (kind) => kind !== "diff" || !!gitRoots.data?.length,
                    )
                    .map((kind) => (
                      <Button
                        key={kind}
                        variant="ghost"
                        size="sm"
                        onClick={() => onOpenTool(kind, session.id, agent.id)}
                      >
                        {t(`workspace.${kind}`)}
                      </Button>
                    ))}
                </>
              )}
              {hasWorkingCopyTools && showBarTopicActions && (
                <span className="topic-context-divider" aria-hidden="true" />
              )}
              {showBarQuietPin && (
                <PinEvidencePopover
                  sessionId={session.id}
                  chatId={session.chatId}
                  align="end"
                  trigger={
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      className="topic-context-icon-action"
                      aria-label={t("chat.evidence.pinTitle")}
                      title={t("chat.evidence.pinTitle")}
                    >
                      <BookmarkPlus className="size-3.5" aria-hidden="true" />
                    </Button>
                  }
                />
              )}
              {workItem.canPromote && (
                <TopicPromoteWorkItemPopover
                  agentId={agent.id}
                  title={resolvedTopicTitle}
                  latestRunId={latestRun?.id}
                  projects={workItem.projects}
                  defaultProjectName={workItem.defaultProjectName}
                  onLocateWorkItem={handleLocateWorkItem}
                  align="end"
                />
              )}
            </div>
          )}
        </div>
      )}
      <div
        className={cn(
          "topic-timeline-wrap",
          hasFloatingEvidences && timelineScrolled && "is-scrolled",
        )}
        onScrollCapture={(event) => {
          if (!hasFloatingEvidences) return;
          const target = event.target as HTMLElement | null;
          if (!target || !target.classList.contains("chat-scroll")) return;
          const next = target.scrollTop > 12;
          setTimelineScrolled((prev) => (prev === next ? prev : next));
        }}
      >
        {!preview.file &&
          (cornerAction ||
            locateWorkItemAction ||
            showFloatingPromote ||
            hasFloatingEvidences ||
            showFloatingQuietPin) && (
            <div className="topic-floating-actions gap-1">
              {cornerAction}
              {locateWorkItemAction}
              {showFloatingPromote && (
                <TopicPromoteWorkItemPopover
                  agentId={agent.id}
                  title={resolvedTopicTitle}
                  latestRunId={latestRun?.id}
                  projects={workItem.projects}
                  defaultProjectName={workItem.defaultProjectName}
                  onLocateWorkItem={handleLocateWorkItem}
                  align="start"
                  trigger={
                    <TopicCornerButton
                      icon={<ListTodo />}
                      label={t("tasks.topicRibbon.promoteToWork")}
                      className="topic-corner-action-quiet"
                      visible={visible}
                    />
                  }
                />
              )}
              {hasFloatingEvidences &&
                (cornerAction ||
                  locateWorkItemAction ||
                  showFloatingPromote) && (
                  <span className="topic-evidence-divider" aria-hidden="true" />
                )}
              {hasFloatingEvidences && (
                <div className="topic-evidence-rail">
                  <SessionEvidencePills
                    evidences={evidences}
                    sessionId={session.id}
                    chatId={session.chatId}
                    maxVisible={3}
                    readOnly={agent.archived}
                    onFillPrompt={handleFillEvidencePrompt}
                    onOpenPath={handleOpenEvidencePath}
                  />
                  {!agent.archived && (
                    <PinEvidencePopover
                      sessionId={session.id}
                      chatId={session.chatId}
                    />
                  )}
                </div>
              )}
              {showFloatingQuietPin && (
                <PinEvidencePopover
                  sessionId={session.id}
                  chatId={session.chatId}
                  align="start"
                  trigger={
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="topic-corner-action topic-corner-action-quiet"
                      aria-label={t("chat.evidence.pinTitle")}
                      title={t("chat.evidence.pinTitle")}
                    >
                      <span
                        className="topic-corner-action-icon"
                        aria-hidden="true"
                      >
                        <BookmarkPlus className="size-3.5" />
                      </span>
                    </Button>
                  }
                />
              )}
            </div>
          )}
        {!preview.file && (
          <ConversationFindBar
            open={find.open}
            query={find.query}
            current={find.current}
            total={find.total}
            searching={find.searching}
            placeholder={t("conversationFind.placeholderTopic")}
            inputRef={find.inputRef}
            onQueryChange={find.onQueryChange}
            onNext={find.onNext}
            onPrevious={find.onPrevious}
            onClose={find.onClose}
          />
        )}
        {waitingForHistory ? (
          <div className="min-h-0 flex-1">
            {query.error ? (
              <ErrorNotice
                error={query.error}
                retry={() => void query.refetch()}
              />
            ) : (
              <Loading />
            )}
          </div>
        ) : (
          <MessageTimeline
            key={session.id}
            items={rows}
            historyAnchor={anchor}
            activitySequence={unreadSequence}
            scrollToEndSeq={topicSendSyncSeq}
            onVisibleEnd={visible && unreadSequence > lastReadCursor ? acknowledgeTopic : undefined}
            tailContentSig={tailContentSig}
            itemKey={topicRowKey}
            messageId={topicMessageId}
            estimateItemSize={estimateTopicItemSize}
            busy={
              query.isFetchingNextPage ||
              (!!activeRun && isWorking(activeRun.status))
            }
            inert={!!preview.file}
            bottomInset={topicDockHeight}
            overlay={<ImagePreview />}
            onLoadNewer={
              query.hasPreviousPage
                ? () => void query.fetchPreviousPage({ cancelRefetch: false })
                : undefined
            }
            loadingNewer={query.isFetching}
            onLatest={anchor ? () => setAnchor(undefined) : undefined}
            onLoadEarlier={
              query.hasNextPage && !query.isFetching && !query.error
                ? () => void query.fetchNextPage({ cancelRefetch: false })
                : undefined
            }
            notice={
              query.error && (
                <ErrorNotice
                  error={query.error}
                  retry={() =>
                    void (query.isFetchPreviousPageError
                      ? query.fetchPreviousPage()
                      : query.isFetchNextPageError
                        ? query.fetchNextPage()
                        : query.refetch())
                  }
                />
              )
            }
          >
            {renderTopicTimelineRow}
          </MessageTimeline>
        )}
      </div>
      <ComposerDockBackdrop />
      <footer
        ref={topicDockRef}
        className="topic-composer-wrap composer-dock-floating"
      >
        <ComposerDockSlot />
        <ActiveDelegationsBar
          chatId={session.chatId}
          sessionId={session.id}
          delegations={delegations}
          sessionRuns={runs}
          agents={overview.agents}
          requests={overview.requests}
          onOpenRun={onOpenRun}
        />
        <PendingQuestionPanel
          requests={topicQuestions}
          runs={runs}
          visible={enabled}
        />
        <BackgroundTasksDock
          run={activeRun}
          disabled={agent.archived}
          readOnly={isFeishuBotChat}
        />
        {isFeishuBotChat && !props.composerOverride ? (
          <div className="flex justify-center">
            <div className="composer-dock-pill flex-wrap">
              <p className="text-xs text-muted-foreground">
                {t("channels.continueInFeishu")}
              </p>
              {activeRun &&
                (isWorking(activeRun.status) ||
                  activeRun.status === "waiting_user") && (
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={
                      stopFeishuRun.isPending ||
                      activeRun.status === "cancelling"
                    }
                    onClick={() => stopFeishuRun.mutate(activeRun)}
                  >
                    {t("chat.stop")}
                  </Button>
                )}
            </div>
          </div>
        ) : (
          <Composer
            {...(props.composerOverride ?? {
              agentId: agent.id,
              chatId: session.chatId,
              session,
              profile: agent.profile,
              reply: true,
              newTopicToggle: props.newTopicToggle,
              topicZoom: props.topicZoom,
              activeRun,
              resumableRun,
              queuedRuns,
              hasActiveDelegations: selectSessionDelegations(
                delegations,
                session.id,
                runs,
              ).some((d) => isDelegatedRunActive(d.status)),
              hasHistory:
                Boolean(props.source) ||
                Boolean(session.handoffFrom) ||
                Boolean(session.opening?.brief.trim()) ||
                runs.some((run) => isSettledHistoryStatus(run.status)) ||
                Boolean(query.hasNextPage),
              archived: agent.archived,
              visible: enabled,
              onSent: handleSent,
              onOpenHandoffTopic: handleOpenHandoffTopic,
            })}
          />
        )}
      </footer>
    </section>
    </SubagentInspectorShell>
  );
}
