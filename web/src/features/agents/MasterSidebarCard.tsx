import {
  memo,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent,
  type ReactNode,
} from "react";
import { useMutation } from "@tanstack/react-query";
import {
  Bot,
  Check,
  CheckCheck,
  CircleAlert,
  CircleHelp,
  CirclePause,
  CircleUser,
  Clock,
  Layers,
  LoaderCircle,
  MessageCircle,
  Monitor,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  HostProvider,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type { Agent, Answer } from "@/api/types.gen";
import type { MasterChatStatus } from "@/components/workbench/chatHistoryModel";
import { Button } from "@/components/ui/button";
import {
  Popover,
  PopoverAnchor,
  PopoverContent,
} from "@/components/ui/popover";
import { formatCompactTime } from "@/features/chat/messageTime";
import {
  RemoteDelegationDialog,
  type RemoteDelegationTarget,
} from "@/features/chat/RemoteDelegationDialog";
import type {
  AttentionDomainCounts,
  AttentionItem,
} from "@/features/inbox/attentionModel";
import {
  masterPadTouchesStorageKey,
  useMasterPadSummary,
  useMasterPadTouches,
  type MasterSideOpenTarget,
} from "@/features/inbox/MasterTasksPad";
import {
  collectMasterPadReadBatch,
  summarizeMasterSidebar,
  type PadReadSessionMark,
  type PadTaskItem,
} from "@/features/inbox/masterTasksPadModel";
import { cn } from "@/lib/utils";
import { AgentAvatar } from "./AgentAvatar";
import { AgentBackgroundRing, AgentWorkingBars } from "./AgentWorkingBars";

type PopoverFilter = "all" | "topic" | "delegation";

export interface MasterSidebarEntry {
  hostId: HostId;
  agent: Agent;
  key: string;
  domainCounts: AttentionDomainCounts;
}

const HOVER_OPEN_DELAY_MS = 140;
const HOVER_CLOSE_DELAY_MS = 180;

function MainThreadCue({ status }: { status?: MasterChatStatus }) {
  const { t } = useTranslation();
  if (!status) return null;
  switch (status) {
    case "running":
      return (
        <span
          className="sidebar-secretary-main-cue"
          role="status"
          aria-label={t("agents.working")}
          title={t("agents.working")}
        >
          <AgentWorkingBars />
        </span>
      );
    case "background":
    case "background_quiet": {
      const quiet = status === "background_quiet";
      const label = t(
        quiet
          ? "chat.backgroundTasks.sidebarQuiet"
          : "chat.backgroundTasks.sidebarWaiting",
      );
      return (
        <span
          className="sidebar-secretary-main-cue"
          role="status"
          aria-label={label}
          title={label}
        >
          <AgentBackgroundRing quiet={quiet} />
        </span>
      );
    }
    case "waiting_user":
      return (
        <CirclePause
          className="sidebar-secretary-main-icon is-attention"
          role="status"
          aria-label={t("status.waiting_user")}
        />
      );
    case "waiting_blocked":
      return (
        <CircleAlert
          className="sidebar-secretary-main-icon is-attention"
          role="status"
          aria-label={t("after.statusBlocked")}
        />
      );
    case "unknown":
      return (
        <CircleHelp
          className="sidebar-secretary-main-icon is-attention"
          role="status"
          aria-label={t("status.unknown")}
        />
      );
    case "waiting":
    case "queued":
    case "paused":
      return (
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
    case "unread":
      return (
        <span
          className="agent-unread"
          role="status"
          aria-label={t("chat.topicStatus.unread")}
          title={t("chat.topicStatus.unread")}
        />
      );
  }
}

function MiniDelegationLead({ item }: { item: PadTaskItem }) {
  if (item.agent) {
    return (
      <span className="sidebar-secretary-mini-avatar">
        <AgentAvatar agent={item.agent} size="xs" />
      </span>
    );
  }
  if (item.remoteDeviceName) {
    return (
      <span
        className="sidebar-secretary-mini-avatar is-glyph"
        aria-hidden="true"
      >
        <Monitor className="size-2.5" />
      </span>
    );
  }
  if (item.subagent) {
    return (
      <span
        className="sidebar-secretary-mini-avatar is-glyph"
        aria-hidden="true"
      >
        <Bot className="size-2.5" />
      </span>
    );
  }
  return (
    <span className="sidebar-secretary-mini-avatar is-glyph" aria-hidden="true">
      <CircleUser className="size-2.5" />
    </span>
  );
}

function PopoverItemLead({ item }: { item: PadTaskItem }) {
  if (item.kind === "topic") {
    return (
      <span className="master-pop-lead" aria-hidden="true">
        <MessageCircle className="size-3.5 text-muted-foreground" />
      </span>
    );
  }
  return (
    <span className="master-pop-lead" aria-hidden="true">
      {item.agent ? (
        <AgentAvatar agent={item.agent} size="xs" />
      ) : item.subagent ? (
        <span className="master-pop-glyph">
          <Bot className="size-2.5" />
        </span>
      ) : item.remoteDeviceName ? (
        <span className="master-pop-glyph">
          <Monitor className="size-2.5" />
        </span>
      ) : (
        <CircleUser className="size-3.5 text-muted-foreground" />
      )}
      {item.remoteDeviceName && item.agent && (
        <span className="master-pop-remote-badge">
          <Monitor className="size-2" />
        </span>
      )}
    </span>
  );
}

function PopoverItemStatus({ item }: { item: PadTaskItem }) {
  switch (item.detailStatus) {
    case "approval":
    case "waiting_reply":
      return (
        <CirclePause
          className="master-pop-status is-attention"
          aria-hidden="true"
        />
      );
    case "needs_check":
      return (
        <CircleAlert
          className="master-pop-status is-attention"
          aria-hidden="true"
        />
      );
    case "running":
      return (
        <LoaderCircle
          className="master-pop-status animate-spin motion-reduce:animate-none"
          aria-hidden="true"
        />
      );
    case "queued":
    case "paused":
      return <Clock className="master-pop-status" aria-hidden="true" />;
    default:
      break;
  }
  if (item.unread) {
    return <span className="master-pop-unread" aria-hidden="true" />;
  }
  return <Check className="master-pop-status is-done" aria-hidden="true" />;
}

function MasterSidebarCardInner({
  host,
  entry,
  selected,
  attentionCount,
  mainStatus,
  masterChatId,
  pendingItems,
  readCursors,
  activeSideSessionId,
  onOpenAttention,
  onPreviewAttention,
  onOpenProfile,
  onOpenSideItem,
  onMarkRead,
}: {
  host: HostRuntime;
  entry: MasterSidebarEntry;
  selected: boolean;
  attentionCount: number;
  mainStatus?: MasterChatStatus;
  masterChatId?: string;
  pendingItems: AttentionItem[];
  readCursors?: Readonly<Record<string, number>>;
  activeSideSessionId?: string;
  onOpenAttention: () => void;
  onPreviewAttention?: () => void;
  onOpenProfile?: () => void;
  onOpenSideItem?: (target: MasterSideOpenTarget) => void;
  onMarkRead?: (hostId: HostId, items: PadReadSessionMark[]) => void;
}) {
  const { t, i18n } = useTranslation();
  const secretaryMatch = useMemo(
    () => ({
      hostId: entry.hostId,
      agent: entry.agent,
      isRemote: host.isRemote,
    }),
    [entry.hostId, entry.agent, host.isRemote],
  );
  const padSummary = useMasterPadSummary({
    secretary: secretaryMatch,
    masterChatId,
    pendingItems,
    readCursors,
  });
  const { touched, touch, touchMany } = useMasterPadTouches(
    masterPadTouchesStorageKey(entry.hostId, masterChatId),
  );
  const summary = useMemo(
    () =>
      summarizeMasterSidebar(
        padSummary.activeItems,
        padSummary.doneItems,
        touched,
      ),
    [padSummary.activeItems, padSummary.doneItems, touched],
  );

  const [popoverOpen, setPopoverOpen] = useState(false);
  const [popoverPinned, setPopoverPinned] = useState(false);
  const [filter, setFilter] = useState<PopoverFilter>("all");
  const [remoteTarget, setRemoteTarget] =
    useState<RemoteDelegationTarget | null>(null);

  const hoverTimerRef = useRef<number | null>(null);
  const clearHoverTimer = useCallback(() => {
    if (hoverTimerRef.current !== null) {
      window.clearTimeout(hoverTimerRef.current);
      hoverTimerRef.current = null;
    }
  }, []);

  useEffect(() => clearHoverTimer, [clearHoverTimer]);

  const effectivePopoverOpen = summary.hasPopoverItems && popoverOpen;
  const activeFilter: PopoverFilter =
    summary.topicVisibleCount > 0 && summary.delegationVisibleCount > 0
      ? filter
      : "all";

  const closePopover = useCallback(() => {
    clearHoverTimer();
    setPopoverOpen(false);
    setPopoverPinned(false);
  }, [clearHoverTimer]);

  const scheduleHoverOpen = useCallback(
    (pointerType: string) => {
      if (pointerType === "touch" || !summary.hasPopoverItems) return;
      clearHoverTimer();
      if (popoverOpen) return;
      hoverTimerRef.current = window.setTimeout(() => {
        hoverTimerRef.current = null;
        setPopoverOpen(true);
      }, HOVER_OPEN_DELAY_MS);
    },
    [clearHoverTimer, popoverOpen, summary.hasPopoverItems],
  );

  const scheduleHoverClose = useCallback(
    (pointerType: string) => {
      if (pointerType === "touch" || popoverPinned) return;
      clearHoverTimer();
      hoverTimerRef.current = window.setTimeout(() => {
        hoverTimerRef.current = null;
        setPopoverOpen(false);
      }, HOVER_CLOSE_DELAY_MS);
    },
    [clearHoverTimer, popoverPinned],
  );

  const handleTelemetryClick = useCallback(
    (event: MouseEvent<HTMLButtonElement>) => {
      event.stopPropagation();
      if (!summary.hasPopoverItems) return;
      clearHoverTimer();
      if (popoverOpen && popoverPinned) {
        setPopoverOpen(false);
        setPopoverPinned(false);
      } else {
        setPopoverOpen(true);
        setPopoverPinned(true);
      }
    },
    [clearHoverTimer, popoverOpen, popoverPinned, summary.hasPopoverItems],
  );

  const approveMutation = useMutation({
    mutationFn: (item: PadTaskItem) => {
      const req = item.directApprovalRequest;
      if (!req) return Promise.resolve();
      const answer: Answer = { allow: true, answers: {} };
      if (item.isRemoteApproval && item.remoteRowId) {
        return host.api(`/delegations/remote/${item.remoteRowId}/answer`, {
          requestId: req.id,
          answer,
        });
      }
      return host.api(`/requests/${encodeURIComponent(req.id)}/answer`, answer);
    },
    onSuccess: () => {
      void host.client.invalidateQueries({ queryKey: ["overview"] });
      void host.client.invalidateQueries({ queryKey: ["delegations"] });
      toast.success(t("attentionInbox.receiptAllowed"));
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const handleOpenItem = useCallback(
    (item: PadTaskItem) => {
      closePopover();
      if (item.remoteTarget) {
        touch(item.id);
        setRemoteTarget(item.remoteTarget);
        return;
      }
      onOpenSideItem?.({
        agentId: item.agentId,
        chatId: item.chatId,
        sessionId: item.sessionId,
        runId: item.runId,
        title: item.title,
        topic: item.kind === "topic",
      });
    },
    [closePopover, onOpenSideItem, touch],
  );

  const attentionDomainText = useMemo(() => {
    const { agent, automation, works } = entry.domainCounts;
    return [
      agent > 0 ? t("masterSidebar.domainBlocked", { count: agent }) : "",
      automation > 0
        ? t("masterSidebar.domainAutomation", { count: automation })
        : "",
      works > 0 ? t("masterSidebar.domainWorks", { count: works }) : "",
    ]
      .filter(Boolean)
      .join(" · ");
  }, [entry.domainCounts, t]);

  const filteredItems = useMemo(
    () =>
      summary.visibleItems.filter((item) => {
        if (activeFilter === "topic") return item.kind === "topic";
        if (activeFilter === "delegation") return item.kind === "delegation";
        return true;
      }),
    [summary.visibleItems, activeFilter],
  );

  const waitingGroup = filteredItems.filter((i) => i.status === "waiting");
  const topicGroup = filteredItems.filter(
    (i) => i.kind === "topic" && i.status === "running",
  );
  const delegationGroup = filteredItems.filter(
    (i) => i.kind === "delegation" && i.status === "running",
  );
  const doneGroup = filteredItems.filter((i) => i.status === "done");
  const doneReadBatch = useMemo(
    () => collectMasterPadReadBatch(doneGroup),
    [doneGroup],
  );
  const canMarkDoneRead =
    (Boolean(onMarkRead) && doneReadBatch.sessions.length > 0) ||
    doneReadBatch.touchIds.length > 0;
  const handleMarkDoneRead = useCallback(() => {
    if (!canMarkDoneRead) return;
    if (doneReadBatch.sessions.length > 0) {
      onMarkRead?.(entry.hostId, doneReadBatch.sessions);
    }
    if (doneReadBatch.touchIds.length > 0) {
      touchMany(doneReadBatch.touchIds);
    }
    if (!summary.hasActive && activeFilter === "all") {
      closePopover();
    }
  }, [
    canMarkDoneRead,
    doneReadBatch,
    onMarkRead,
    entry.hostId,
    touchMany,
    summary.hasActive,
    activeFilter,
    closePopover,
  ]);

  const showUnreadCornerDot =
    summary.unreadDoneItems.length > 0 && !summary.hasActive;

  const avatarEl = <AgentAvatar agent={entry.agent} />;
  const profileLabel = t("agents.openProfile", { name: entry.agent.name });

  const renderAvatarStack = () =>
    summary.avatarLeads.length > 0 ? (
      <span className="sidebar-secretary-avatar-stack" aria-hidden="true">
        {summary.avatarLeads.map((lead) => (
          <MiniDelegationLead key={lead.id} item={lead} />
        ))}
      </span>
    ) : null;

  const renderLine2Content = (): ReactNode => {
    const topicCount = summary.activeTopics.length;
    const delegCount = summary.activeDelegations.length;
    if (topicCount > 0 && delegCount > 0) {
      return (
        <>
          <span className="sidebar-secretary-metric tabular-nums">
            <MessageCircle
              className="sidebar-secretary-metric-icon"
              aria-hidden="true"
            />
            <span>{topicCount}</span>
            <span className="sidebar-secretary-unit">
              {t("masterSidebar.topicShort")}
            </span>
          </span>
          <span className="sidebar-secretary-sep" aria-hidden="true">
            ·
          </span>
          <span className="sidebar-secretary-metric tabular-nums">
            {renderAvatarStack()}
            <span>{delegCount}</span>
            <span className="sidebar-secretary-unit">
              {t("masterSidebar.subagentShort")}
            </span>
          </span>
          {summary.hasWaiting && (
            <span
              className="sidebar-secretary-attn-dot"
              aria-label={t("masterPad.waiting")}
              title={t("masterPad.waiting")}
            />
          )}
        </>
      );
    }
    if (topicCount > 0) {
      return (
        <>
          <span className="sidebar-secretary-metric truncate tabular-nums">
            <MessageCircle
              className="sidebar-secretary-metric-icon"
              aria-hidden="true"
            />
            <span className="truncate">
              {t("masterSidebar.topicsRunning", { count: topicCount })}
            </span>
          </span>
          {summary.hasWaiting && (
            <span
              className="sidebar-secretary-attn-dot"
              aria-label={t("masterPad.waiting")}
              title={t("masterPad.waiting")}
            />
          )}
        </>
      );
    }
    if (delegCount > 0) {
      return (
        <>
          <span className="sidebar-secretary-metric truncate tabular-nums">
            {renderAvatarStack()}
            <span className="truncate">
              {t("masterSidebar.subagentsRunning", { count: delegCount })}
            </span>
          </span>
          {summary.hasWaiting && (
            <span
              className="sidebar-secretary-attn-dot"
              aria-label={t("masterPad.waiting")}
              title={t("masterPad.waiting")}
            />
          )}
        </>
      );
    }
    if (summary.unreadDoneItems.length > 0) {
      return (
        <>
          <span className="agent-unread" aria-hidden="true" />
          <span className="truncate tabular-nums">
            {t("masterSidebar.recentDone", {
              count: summary.unreadDoneItems.length,
            })}
          </span>
        </>
      );
    }
    return null;
  };

  const renderPopoverSection = (
    label: string,
    items: PadTaskItem[],
    isAttention = false,
    action?: ReactNode,
  ) => {
    if (!items.length) return null;
    return (
      <div className="master-pop-section">
        <div
          className={cn(
            "master-pop-section-label",
            isAttention && "is-attention",
          )}
        >
          {action ? (
            <>
              <span className="master-pop-section-heading">
                <span>{label}</span>
                <span className="tabular-nums">{items.length}</span>
              </span>
              {action}
            </>
          ) : (
            <>
              <span>{label}</span>
              <span className="tabular-nums">{items.length}</span>
            </>
          )}
        </div>
        {items.map((item) => {
          const isItemSelected = Boolean(
            activeSideSessionId && activeSideSessionId === item.sessionId,
          );
          const actorLabel =
            item.kind === "topic"
              ? t("masterSidebar.topicMeta")
              : item.subagent
                ? item.subagentModel || t("chat.subagent")
                : item.agentName || t("chat.delegationAgent");
          const timeLabel =
            item.sortTime > 10_000
              ? formatCompactTime(item.sortTime, i18n.language)
              : "";
          return (
            <div
              key={item.id}
              role="button"
              tabIndex={0}
              className={cn("master-pop-row", isItemSelected && "is-selected")}
              onClick={() => handleOpenItem(item)}
              onKeyDown={(event) => {
                if (event.target !== event.currentTarget) return;
                if (event.key === "Enter" || event.key === " ") {
                  event.preventDefault();
                  handleOpenItem(item);
                }
              }}
            >
              <PopoverItemLead item={item} />
              <span className="master-pop-row-body">
                <span className="master-pop-row-title truncate">
                  {item.title}
                </span>
                <span className="master-pop-row-meta tabular-nums">
                  <span className="truncate">{actorLabel}</span>
                  {item.remoteDeviceName && (
                    <span className="truncate">· {item.remoteDeviceName}</span>
                  )}
                  {timeLabel && <span className="shrink-0">· {timeLabel}</span>}
                </span>
              </span>
              {item.directApprovalRequest ? (
                <button
                  type="button"
                  className="master-pop-approve"
                  disabled={approveMutation.isPending}
                  onClick={(event) => {
                    event.stopPropagation();
                    approveMutation.mutate(item);
                  }}
                  onKeyDown={(event) => event.stopPropagation()}
                >
                  {t("masterPad.approve")}
                </button>
              ) : (
                <PopoverItemStatus item={item} />
              )}
            </div>
          );
        })}
      </div>
    );
  };

  const popoverSummaryLabel = useMemo(() => {
    const parts: string[] = [];
    if (summary.activeTopics.length > 0) {
      parts.push(
        `${summary.activeTopics.length} ${t("masterSidebar.topicShort")}`,
      );
    }
    if (summary.activeDelegations.length > 0) {
      parts.push(
        `${summary.activeDelegations.length} ${t("masterSidebar.subagentShort")}`,
      );
    }
    if (!parts.length && summary.unreadDoneItems.length > 0) {
      parts.push(
        t("masterSidebar.recentDoneShort", {
          count: summary.unreadDoneItems.length,
        }),
      );
    }
    return parts.join(" · ");
  }, [
    summary.activeTopics.length,
    summary.activeDelegations.length,
    summary.unreadDoneItems.length,
    t,
  ]);

  return (
    <>
      <Popover
        open={effectivePopoverOpen}
        onOpenChange={(next) => {
          if (!next) closePopover();
        }}
      >
        <PopoverAnchor asChild>
          <div className="sidebar-secretary-row">
            <span className="sidebar-secretary-avatar-wrap">
              {onOpenProfile ? (
                <Button
                  variant="ghost"
                  className="agent-profile-trigger size-auto rounded-full border-0 p-0"
                  aria-label={profileLabel}
                  title={profileLabel}
                  onClick={(event) => {
                    event.stopPropagation();
                    onOpenProfile();
                  }}
                >
                  {avatarEl}
                </Button>
              ) : (
                avatarEl
              )}
              {showUnreadCornerDot && (
                <span
                  className="sidebar-secretary-corner-dot"
                  aria-hidden="true"
                />
              )}
            </span>

            <div className="sidebar-secretary-body">
              <div className="sidebar-secretary-title-row">
                <button
                  type="button"
                  className="sidebar-secretary-chat"
                  aria-current={selected ? "page" : undefined}
                  title={`${entry.agent.name} · ${t("attentionInbox.sidebarHint")}`}
                  onFocus={onPreviewAttention}
                  onPointerDown={(event) => {
                    if (event.button === 0) onPreviewAttention?.();
                  }}
                  onPointerEnter={(event) => {
                    if (event.pointerType === "touch" || !onPreviewAttention) return;
                    const btn = event.currentTarget;
                    window.setTimeout(() => {
                      if (btn.matches(":hover")) onPreviewAttention();
                    }, 100);
                  }}
                  onClick={() => onOpenAttention()}
                >
                  <span className="sidebar-secretary-name">
                    {entry.agent.name}
                  </span>
                  <MainThreadCue status={mainStatus} />
                </button>
                {attentionCount > 0 && (
                  <button
                    type="button"
                    className="pending-mark sidebar-secretary-pending"
                    aria-label={t("masterSidebar.pendingCount", {
                      count: attentionCount,
                    })}
                    title={t("masterSidebar.pendingCount", {
                      count: attentionCount,
                    })}
                    onClick={(event) => {
                      event.stopPropagation();
                      onOpenAttention();
                    }}
                  >
                    <CirclePause aria-hidden="true" />
                    <span>{attentionCount}</span>
                  </button>
                )}
              </div>

              {summary.hasPopoverItems ? (
                <button
                  type="button"
                  className="sidebar-secretary-telemetry"
                  aria-haspopup="dialog"
                  aria-expanded={effectivePopoverOpen}
                  title={t("masterSidebar.telemetryHint")}
                  onClick={handleTelemetryClick}
                  onPointerEnter={(event) =>
                    scheduleHoverOpen(event.pointerType)
                  }
                  onPointerLeave={(event) =>
                    scheduleHoverClose(event.pointerType)
                  }
                >
                  {renderLine2Content()}
                </button>
              ) : (
                <span className="sidebar-secretary-sub">
                  {attentionCount > 0 && attentionDomainText
                    ? attentionDomainText
                    : t("masterSidebar.ready")}
                </span>
              )}
            </div>
          </div>
        </PopoverAnchor>

        {summary.hasPopoverItems && (
          <PopoverContent
            side="right"
            align="start"
            sideOffset={8}
            className="master-sidebar-popover"
            onOpenAutoFocus={(event) => {
              if (!popoverPinned) event.preventDefault();
            }}
            onPointerEnter={clearHoverTimer}
            onPointerLeave={(event) => scheduleHoverClose(event.pointerType)}
          >
            <div className="master-pop-head">
              <span className="master-pop-title">
                <Layers className="size-3.5 shrink-0" aria-hidden="true" />
                <span>{t("masterSidebar.liveTitle")}</span>
              </span>
              {popoverSummaryLabel && (
                <span className="master-pop-counts tabular-nums">
                  {popoverSummaryLabel}
                </span>
              )}
            </div>

            {summary.topicVisibleCount > 0 &&
              summary.delegationVisibleCount > 0 && (
                <div className="master-pop-tabs tabular-nums" role="tablist">
                  <button
                    type="button"
                    role="tab"
                    aria-selected={activeFilter === "all"}
                    className={cn(
                      "master-pop-tab",
                      activeFilter === "all" && "is-active",
                    )}
                    onClick={() => setFilter("all")}
                  >
                    {t("masterSidebar.filterAll", {
                      count: summary.visibleItems.length,
                    })}
                  </button>
                  <button
                    type="button"
                    role="tab"
                    aria-selected={activeFilter === "topic"}
                    className={cn(
                      "master-pop-tab",
                      activeFilter === "topic" && "is-active",
                    )}
                    onClick={() => setFilter("topic")}
                  >
                    {t("masterSidebar.filterTopics", {
                      count: summary.topicVisibleCount,
                    })}
                  </button>
                  <button
                    type="button"
                    role="tab"
                    aria-selected={activeFilter === "delegation"}
                    className={cn(
                      "master-pop-tab",
                      activeFilter === "delegation" && "is-active",
                    )}
                    onClick={() => setFilter("delegation")}
                  >
                    {t("masterSidebar.filterSubagents", {
                      count: summary.delegationVisibleCount,
                    })}
                  </button>
                </div>
              )}

            <div className="master-pop-list">
              {renderPopoverSection(
                t("masterSidebar.groupWaiting"),
                waitingGroup,
                true,
              )}
              {renderPopoverSection(
                t("masterSidebar.groupTopics"),
                topicGroup,
                false,
              )}
              {renderPopoverSection(
                t("masterSidebar.groupSubagents"),
                delegationGroup,
                false,
              )}
              {renderPopoverSection(
                t("masterSidebar.groupDone"),
                doneGroup,
                false,
                canMarkDoneRead ? (
                  <button
                    type="button"
                    className="master-pop-mark-read"
                    title={t("masterSidebar.markAllRead")}
                    aria-label={t("masterSidebar.markAllRead")}
                    onClick={(event) => {
                      event.stopPropagation();
                      handleMarkDoneRead();
                    }}
                  >
                    <CheckCheck className="size-3 shrink-0" aria-hidden="true" />
                    <span>{t("masterSidebar.markAllRead")}</span>
                  </button>
                ) : undefined,
              )}
            </div>

            <div className="master-pop-foot">
              <span>{t("masterSidebar.popoverHint")}</span>
              <button
                type="button"
                className="master-pop-close"
                onClick={closePopover}
              >
                {t("masterSidebar.close")}
              </button>
            </div>
          </PopoverContent>
        )}
      </Popover>

      <RemoteDelegationDialog
        target={remoteTarget}
        onOpenChange={(open) => {
          if (!open) setRemoteTarget(null);
        }}
      />
    </>
  );
}

export const MasterSidebarCard = memo(function MasterSidebarCard({
  entry,
  selected,
  attentionCount,
  mainStatus,
  masterChatId,
  pendingItems,
  readCursors,
  activeSideSessionId,
  onOpenAttention,
  onPreviewAttention,
  onOpenProfile,
  onOpenSideItem,
  onMarkRead,
}: {
  entry: MasterSidebarEntry;
  selected: boolean;
  attentionCount: number;
  mainStatus?: MasterChatStatus;
  masterChatId?: string;
  pendingItems: AttentionItem[];
  readCursors?: Readonly<Record<string, number>>;
  activeSideSessionId?: string;
  onOpenAttention: () => void;
  onPreviewAttention?: () => void;
  onOpenProfile?: () => void;
  onOpenSideItem?: (target: MasterSideOpenTarget) => void;
  onMarkRead?: (hostId: HostId, items: PadReadSessionMark[]) => void;
}) {
  const registry = useHostRegistry();
  const host = registry.getHost(entry.hostId);
  if (!host) return null;
  return (
    <HostProvider host={host}>
      <MasterSidebarCardInner
        host={host}
        entry={entry}
        selected={selected}
        attentionCount={attentionCount}
        mainStatus={mainStatus}
        masterChatId={masterChatId}
        pendingItems={pendingItems}
        readCursors={readCursors}
        activeSideSessionId={activeSideSessionId}
        onOpenAttention={onOpenAttention}
        onPreviewAttention={onPreviewAttention}
        onOpenProfile={onOpenProfile}
        onOpenSideItem={onOpenSideItem}
        onMarkRead={onMarkRead}
      />
    </HostProvider>
  );
});
