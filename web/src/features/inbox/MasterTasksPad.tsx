import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  Bot,
  Check,
  CheckCheck,
  ChevronDown,
  ChevronRight,
  CircleAlert,
  CirclePause,
  CircleUser,
  Clock,
  Hourglass,
  Layers,
  LoaderCircle,
  MessageCircle,
  Monitor,
} from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { fetchLocalOverview } from "@/api/client";
import {
  HostProvider,
  useHostRegistry,
  type HostId,
  type HostRuntime,
} from "@/api/hostContext";
import type { Answer, Overview } from "@/api/types.gen";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { AgentAvatar } from "@/features/agents/AgentAvatar";
import { formatCompactTime } from "@/features/chat/messageTime";
import { chatDelegationsQuery } from "@/features/chat/queries";
import {
  RemoteDelegationDialog,
  type RemoteDelegationTarget,
} from "@/features/chat/RemoteDelegationDialog";
import { usePrefersReducedMotion } from "@/hooks/usePrefersReducedMotion";
import { cn } from "@/lib/utils";
import type { SecretaryAgentMatch, AttentionItem } from "./attentionModel";
import {
  arrangeMasterPad,
  collectMasterPadReadBatch,
  isMasterPadCardOpen,
  nextPadPhaseChangeAt,
  reconcileMasterPadOpenOnRowsChange,
  selectMasterPadItems,
  toggleMasterPadOpen,
  type MasterPadOpenState,
  type PadClearedRow,
  type PadReadSessionMark,
  type PadTaskDetailStatus,
  type PadTaskItem,
  type PadVisibleRow,
} from "./masterTasksPadModel";

export interface MasterSideOpenTarget {
  agentId: string;
  chatId: string;
  sessionId: string;
  runId?: string;
  title: string;
  topic?: boolean;
}

const EXPANDED_STORAGE_KEY = "lever:master:tasksPadOpen";
const TOUCH_RETENTION_MS = 2 * 24 * 60 * 60 * 1000;
const MAX_CLEARED_ROWS = 8;
const MAX_TIMER_MS = 60 * 60 * 1000;

export type MasterPadOverviewRun = Pick<
  import("@/api/types.gen").Run,
  "id" | "sessionId" | "status" | "createdAt" | "startedAt" | "finishedAt"
>;

export type MasterPadOverviewSlice = {
  agents: Overview["agents"];
  conversations: Overview["conversations"];
  runs: MasterPadOverviewRun[];
  requests: Overview["requests"];
};

const masterPadOverviewCache = new WeakMap<
  Overview["agents"],
  {
    conversations: Overview["conversations"];
    requests: Overview["requests"];
    result: MasterPadOverviewSlice;
  }
>();

const selectMasterPadOverview = (data: Overview): MasterPadOverviewSlice => {
  const cached = masterPadOverviewCache.get(data.agents);
  if (
    cached &&
    cached.conversations === data.conversations &&
    cached.requests === data.requests &&
    cached.result.runs.length === data.runs.length &&
    data.runs.every((run, idx) => {
      const prev = cached.result.runs[idx];
      return (
        prev.id === run.id &&
        prev.sessionId === run.sessionId &&
        prev.status === run.status &&
        prev.createdAt === run.createdAt &&
        prev.startedAt === run.startedAt &&
        prev.finishedAt === run.finishedAt
      );
    })
  ) {
    return cached.result;
  }
  const result: MasterPadOverviewSlice = {
    agents: data.agents,
    conversations: data.conversations,
    runs: data.runs.map((run) => ({
      id: run.id,
      sessionId: run.sessionId,
      status: run.status,
      createdAt: run.createdAt,
      startedAt: run.startedAt,
      finishedAt: run.finishedAt,
    })),
    requests: data.requests,
  };
  masterPadOverviewCache.set(data.agents, {
    conversations: data.conversations,
    requests: data.requests,
    result,
  });
  return result;
};

export function useMasterPadSummary({
  secretary,
  masterChatId,
  pendingItems,
  readCursors,
  enabled = true,
}: {
  secretary?: SecretaryAgentMatch;
  masterChatId?: string;
  pendingItems: AttentionItem[];
  readCursors?: Readonly<Record<string, number>>;
  enabled?: boolean;
}) {
  const registry = useHostRegistry();
  const host = secretary ? registry.getHost(secretary.hostId) : undefined;
  const queryEnabled = enabled && Boolean(host && masterChatId);
  const overview = useQuery<Overview, Error, MasterPadOverviewSlice>(
    {
      queryKey: ["overview"],
      queryFn: fetchLocalOverview,
      staleTime: Infinity,
      enabled: queryEnabled,
      subscribed: queryEnabled,
      select: selectMasterPadOverview,
    },
    host?.client,
  );
  const delegations = useQuery(
    {
      ...chatDelegationsQuery(masterChatId ?? ""),
      enabled: queryEnabled,
      subscribed: queryEnabled,
    },
    host?.client,
  );

  return useMemo(() => {
    if (!secretary || !masterChatId || !overview.data) {
      return {
        activeItems: [] as PadTaskItem[],
        doneItems: [] as PadTaskItem[],
        waitingCount: 0,
        host,
      };
    }
    const result = selectMasterPadItems({
      masterChatId,
      overview: overview.data,
      delegations: delegations.data,
      pendingItems,
      readCursors,
    });
    return { ...result, host };
  }, [
    secretary,
    masterChatId,
    overview.data,
    delegations.data,
    pendingItems,
    readCursors,
    host,
  ]);
}

function readStoredExpanded(): boolean {
  try {
    return localStorage.getItem(EXPANDED_STORAGE_KEY) !== "0";
  } catch {
    return true;
  }
}

function writeStoredExpanded(expanded: boolean) {
  try {
    localStorage.setItem(EXPANDED_STORAGE_KEY, expanded ? "1" : "0");
  } catch {
    // Ignore storage errors in restricted environments.
  }
}

function readTouches(key: string): Record<string, number> {
  try {
    const parsed: unknown = JSON.parse(localStorage.getItem(key) ?? "{}");
    if (!parsed || typeof parsed !== "object") return {};
    const out: Record<string, number> = {};
    for (const [id, value] of Object.entries(parsed)) {
      if (typeof value === "number" && Number.isFinite(value)) out[id] = value;
    }
    return out;
  } catch {
    return {};
  }
}

const padTouchListeners = new Map<string, Set<() => void>>();

function notifyPadTouchListeners(storageKey: string) {
  const listeners = padTouchListeners.get(storageKey);
  if (!listeners) return;
  for (const listener of listeners) listener();
}

export function masterPadTouchesStorageKey(
  hostId: HostId,
  masterChatId?: string,
): string {
  return `lever:master:padTouched:${hostId}:${masterChatId ?? "default"}`;
}

/**
 * Local "last viewed" timestamps for pad items. They restart the grace period
 * when the user leaves a result, and mark remote results as seen. Shared across
 * the sidebar popover and in-chat pad via storageKey listeners.
 */
export function useMasterPadTouches(storageKey: string) {
  const [state, setState] = useState(() => ({
    key: storageKey,
    touched: readTouches(storageKey),
  }));
  const touched =
    state.key === storageKey ? state.touched : readTouches(storageKey);

  useEffect(() => {
    setState({ key: storageKey, touched: readTouches(storageKey) });
    let set = padTouchListeners.get(storageKey);
    if (!set) {
      set = new Set();
      padTouchListeners.set(storageKey, set);
    }
    const sync = () => {
      setState({ key: storageKey, touched: readTouches(storageKey) });
    };
    set.add(sync);
    return () => {
      set?.delete(sync);
      if (set?.size === 0) padTouchListeners.delete(storageKey);
    };
  }, [storageKey]);

  const touchMany = useCallback(
    (ids: readonly string[]) => {
      if (!ids.length) return;
      const base = readTouches(storageKey);
      const now = Date.now();
      const next: Record<string, number> = {};
      for (const [key, value] of Object.entries(base)) {
        if (now - value < TOUCH_RETENTION_MS) next[key] = value;
      }
      for (const id of ids) {
        if (id) next[id] = now;
      }
      try {
        localStorage.setItem(storageKey, JSON.stringify(next));
      } catch {
        // Ignore storage errors in restricted environments.
      }
      setState({ key: storageKey, touched: next });
      notifyPadTouchListeners(storageKey);
    },
    [storageKey],
  );

  const touch = useCallback(
    (id: string) => {
      touchMany([id]);
    },
    [touchMany],
  );

  return { touched, touch, touchMany };
}

function PadStatus({ row }: { row: PadVisibleRow }) {
  const { item, phase } = row;
  switch (item.detailStatus) {
    case "approval":
    case "waiting_reply":
      return <CirclePause className="master-pad-status is-attention" aria-hidden="true" />;
    case "needs_check":
      return <CircleAlert className="master-pad-status is-attention" aria-hidden="true" />;
    case "running":
      return (
        <LoaderCircle
          className="master-pad-status animate-spin motion-reduce:animate-none"
          aria-hidden="true"
        />
      );
    case "queued":
    case "paused":
      return <Clock className="master-pad-status" aria-hidden="true" />;
    default:
      break;
  }
  if (phase === "unread") {
    return <span className="master-pad-unread" aria-hidden="true" />;
  }
  if (phase === "warning") {
    return <Hourglass className="master-pad-fading" aria-hidden="true" />;
  }
  return <Check className="master-pad-status is-done" aria-hidden="true" />;
}

function PadLead({ item }: { item: PadTaskItem }) {
  if (item.kind === "topic") {
    return <MessageCircle className="size-3.5 text-muted-foreground" aria-hidden="true" />;
  }
  if (item.agent) return <AgentAvatar agent={item.agent} size="xs" />;
  if (item.subagent) {
    return (
      <span className="master-pad-device" aria-hidden="true">
        <Bot className="size-2.5" />
      </span>
    );
  }
  if (item.remoteDeviceName) {
    return (
      <span className="master-pad-device" aria-hidden="true">
        <Monitor className="size-2.5" />
      </span>
    );
  }
  return <CircleUser className="size-3.5 text-muted-foreground" aria-hidden="true" />;
}

function MasterTasksFloatInner({
  host,
  masterChatId,
  activeItems,
  doneItems,
  waitingCount,
  compact,
  compactTrigger = false,
  active = true,
  columnSlot,
  activeSideSessionId,
  onOpenSideItem,
  onMarkRead,
}: {
  host: HostRuntime;
  masterChatId?: string;
  activeItems: PadTaskItem[];
  doneItems: PadTaskItem[];
  waitingCount: number;
  compact: boolean;
  compactTrigger?: boolean;
  active?: boolean;
  columnSlot: HTMLElement | null;
  activeSideSessionId?: string;
  onOpenSideItem?: (target: MasterSideOpenTarget) => void;
  onMarkRead?: (hostId: HostId, items: PadReadSessionMark[]) => void;
}) {
  const { t, i18n } = useTranslation();
  const reducedMotion = usePrefersReducedMotion();
  const [popoverOpen, setPopoverOpen] = useState(false);
  const [clearedOpen, setClearedOpen] = useState(false);
  const [remoteTarget, setRemoteTarget] =
    useState<RemoteDelegationTarget | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const { touched, touch, touchMany } = useMasterPadTouches(
    masterPadTouchesStorageKey(host.id, masterChatId),
  );

  const { visible, cleared } = useMemo(
    () =>
      arrangeMasterPad({
        activeItems,
        doneItems,
        nowMs,
        openSessionId: activeSideSessionId,
        touched,
      }),
    [activeItems, doneItems, nowMs, activeSideSessionId, touched],
  );

  const hasRows = visible.length > 0;
  const [{ openState, lastHasRows }, setPadOpenState] = useState<{
    openState: MasterPadOpenState;
    lastHasRows: boolean;
  }>(() => ({
    openState: {
      storedExpanded: readStoredExpanded(),
      emptyExpanded: false,
    },
    lastHasRows: hasRows,
  }));
  if (lastHasRows !== hasRows) {
    const { next } = reconcileMasterPadOpenOnRowsChange(
      openState,
      lastHasRows,
      hasRows,
    );
    setPadOpenState({ openState: next, lastHasRows: hasRows });
  }
  const persistedExpandedRef = useRef(openState.storedExpanded);
  useEffect(() => {
    if (persistedExpandedRef.current === openState.storedExpanded) return;
    persistedExpandedRef.current = openState.storedExpanded;
    writeStoredExpanded(openState.storedExpanded);
  }, [openState.storedExpanded]);

  // Wake up exactly when the next row dims or is tidied away.
  useEffect(() => {
    if (!active) return;
    const next = nextPadPhaseChangeAt(visible, nowMs);
    if (next === undefined) return;
    const delay = Math.min(Math.max(0, next - Date.now()) + 50, MAX_TIMER_MS);
    const timer = window.setTimeout(() => setNowMs(Date.now()), delay);
    return () => window.clearTimeout(timer);
  }, [active, visible, nowMs]);

  // Leaving a result in the side pane restarts its grace period.
  const itemsRef = useRef<PadTaskItem[]>([]);
  useEffect(() => {
    itemsRef.current = [...activeItems, ...doneItems];
  }, [activeItems, doneItems]);
  const previousSideRef = useRef(activeSideSessionId);
  useEffect(() => {
    const previous = previousSideRef.current;
    previousSideRef.current = activeSideSessionId;
    if (!previous || previous === activeSideSessionId) return;
    const left = itemsRef.current.find((item) => item.sessionId === previous);
    if (left) {
      touch(left.id);
      setNowMs(Date.now());
    }
  }, [activeSideSessionId, touch]);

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

  const handleToggleCard = () => {
    setPadOpenState((prev) => {
      const { next } = toggleMasterPadOpen(prev.openState, hasRows);
      return { ...prev, openState: next };
    });
  };

  const handleOpen = (item: PadTaskItem) => {
    setPopoverOpen(false);
    if (item.remoteTarget) {
      touch(item.id);
      setNowMs(Date.now());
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
  };

  const statusText = (detailStatus: PadTaskDetailStatus) => {
    switch (detailStatus) {
      case "approval":
        return t("masterPad.waiting");
      case "waiting_reply":
        return t("masterPad.waitingReply");
      case "needs_check":
        return t("masterPad.needsCheck");
      case "queued":
        return t("masterPad.queued");
      case "paused":
        return t("masterPad.paused");
      case "running":
        return t("masterPad.running");
      default:
        return t("masterPad.done");
    }
  };

  const describe = (item: PadTaskItem, extra?: string) =>
    [
      item.title,
      [
        item.kind === "delegation" ? item.agentName : t("masterPad.topicMeta"),
        item.remoteDeviceName,
        statusText(item.detailStatus),
      ]
        .filter(Boolean)
        .join(" · "),
      extra,
    ]
      .filter(Boolean)
      .join("\n");

  const unreadRows = visible.filter((row) => row.phase === "unread");
  const unreadCount = unreadRows.length;
  const unreadReadBatch = useMemo(
    () => collectMasterPadReadBatch(unreadRows.map((row) => row.item)),
    [unreadRows],
  );
  const canMarkAllRead =
    (Boolean(onMarkRead) && unreadReadBatch.sessions.length > 0) ||
    unreadReadBatch.touchIds.length > 0;
  const handleMarkAllRead = () => {
    if (!canMarkAllRead) return;
    if (unreadReadBatch.sessions.length > 0) {
      onMarkRead?.(host.id, unreadReadBatch.sessions);
    }
    if (unreadReadBatch.touchIds.length > 0) {
      touchMany(unreadReadBatch.touchIds);
    }
    setNowMs(Date.now());
  };
  const quick = { duration: reducedMotion ? 0 : 0.18, ease: [0.2, 0.8, 0.2, 1] as const };

  const renderRow = (row: PadVisibleRow) => {
    const { item, phase } = row;
    const selected = Boolean(
      activeSideSessionId && activeSideSessionId === item.sessionId,
    );
    const hint =
      phase === "unread"
        ? t("masterPad.unread")
        : phase === "warning"
          ? t("masterPad.fading")
          : undefined;
    return (
      <motion.li
        key={item.id}
        layout={reducedMotion ? false : "position"}
        className="master-pad-row-wrap"
        initial={reducedMotion ? false : { opacity: 0, y: -4 }}
        animate={{ opacity: 1, y: 0, height: 28 }}
        exit={
          reducedMotion
            ? undefined
            : { opacity: 0, x: 6, height: 0, transition: { duration: 0.24 } }
        }
        transition={quick}
      >
        <div
          role="button"
          tabIndex={0}
          className={cn(
            "master-pad-row",
            selected && "is-selected",
            phase === "warning" && "is-fading",
          )}
          title={describe(item, hint)}
          aria-label={describe(item, hint).replace(/\n/g, ", ")}
          aria-current={selected ? "true" : undefined}
          onClick={() => handleOpen(item)}
          onKeyDown={(event) => {
            if (event.target !== event.currentTarget) return;
            if (event.key === "Enter" || event.key === " ") {
              event.preventDefault();
              handleOpen(item);
            }
          }}
        >
          <span className="master-pad-row-lead">
            <PadLead item={item} />
          </span>
          <span className="master-pad-row-title">{item.title}</span>
          <PadStatus row={row} />
          {item.directApprovalRequest && (
            <button
              type="button"
              className="master-pad-approve"
              disabled={approveMutation.isPending}
              onClick={(event) => {
                event.stopPropagation();
                approveMutation.mutate(item);
              }}
              onKeyDown={(event) => event.stopPropagation()}
            >
              {t("masterPad.approve")}
            </button>
          )}
        </div>
      </motion.li>
    );
  };

  const renderCleared = (row: PadClearedRow) => (
    <li key={row.item.id}>
      <button
        type="button"
        className="master-pad-row is-cleared"
        title={describe(row.item)}
        onClick={() => handleOpen(row.item)}
      >
        <span className="master-pad-row-lead">
          <PadLead item={row.item} />
        </span>
        <span className="master-pad-row-title">{row.item.title}</span>
        <span className="master-pad-cleared-time tabular-nums">
          {formatCompactTime(row.clearedAt, i18n.language)}
        </span>
      </button>
    </li>
  );

  const panel = (): ReactNode => (
    <>
      <div className="master-pad-head">
        <span className="master-pad-title tabular-nums">
          <span>{t("masterPad.button")}</span>
          <b>{activeItems.length}</b>
          {waitingCount > 0 && <span className="master-pad-attention" aria-hidden="true" />}
        </span>
        {canMarkAllRead && (
          <button
            type="button"
            className="master-pad-mark-read"
            title={t("masterPad.markAllRead")}
            aria-label={t("masterPad.markAllRead")}
            onClick={handleMarkAllRead}
          >
            <CheckCheck className="size-3 shrink-0" aria-hidden="true" />
            <span>{t("masterPad.markAllRead")}</span>
          </button>
        )}
      </div>
      {visible.length > 0 ? (
        <ul className="master-pad-list">
          <AnimatePresence initial={false}>{visible.map(renderRow)}</AnimatePresence>
        </ul>
      ) : (
        <p className="master-pad-empty">{t("masterPad.empty")}</p>
      )}
      {cleared.length > 0 && (
        <div className="master-pad-foot">
          <button
            type="button"
            className="master-pad-foot-btn tabular-nums"
            aria-expanded={clearedOpen}
            onClick={() => setClearedOpen((open) => !open)}
          >
            <span>{t("masterPad.cleared", { count: cleared.length })}</span>
            {clearedOpen ? (
              <ChevronDown className="size-3.5" />
            ) : (
              <ChevronRight className="size-3.5" />
            )}
          </button>
          {clearedOpen && (
            <ul className="master-pad-cleared">
              {cleared.slice(0, MAX_CLEARED_ROWS).map(renderCleared)}
            </ul>
          )}
        </div>
      )}
    </>
  );

  const triggerDot =
    waitingCount > 0 ? (
      <span className="master-pad-attention" aria-hidden="true" />
    ) : unreadCount > 0 ? (
      <span className="master-pad-unread" aria-hidden="true" />
    ) : null;

  const trigger = (active: boolean, onClick?: () => void) => {
    const label = t(active ? "masterPad.collapse" : "masterPad.expand");
    return (
      <button
        type="button"
        className="master-tab-action-btn master-pad-trigger"
        data-active={active || undefined}
        aria-pressed={onClick ? active : undefined}
        aria-label={label}
        title={label}
        onClick={onClick}
      >
        <Layers className="size-3.5 shrink-0" aria-hidden="true" />
        {!compactTrigger ? (
          <span className="tabular-nums">
            {t("masterPad.button")}
            {activeItems.length > 0 ? ` ${activeItems.length}` : ""}
          </span>
        ) : activeItems.length > 0 ? (
          <span className="tabular-nums">{activeItems.length}</span>
        ) : null}
        {!active && triggerDot}
      </button>
    );
  };

  const cardOpen = isMasterPadCardOpen(openState, hasRows);
  const showCard = !compact && cardOpen;

  const prevShowCardRef = useRef<boolean | undefined>(undefined);
  useLayoutEffect(() => {
    const column = columnSlot?.parentElement;
    if (!column) return;
    const prev = prevShowCardRef.current;
    prevShowCardRef.current = showCard;
    if (showCard) column.setAttribute("data-pad-open", "true");
    else column.removeAttribute("data-pad-open");
    if (prev === undefined || prev === showCard || reducedMotion || !active) {
      column.removeAttribute("data-pad-animated");
      return;
    }
    column.setAttribute("data-pad-animated", "true");
    const timer = window.setTimeout(() => {
      column.removeAttribute("data-pad-animated");
    }, 220);
    return () => {
      window.clearTimeout(timer);
    };
  }, [columnSlot, showCard, reducedMotion, active]);

  useEffect(() => {
    const column = columnSlot?.parentElement;
    return () => {
      column?.removeAttribute("data-pad-open");
      column?.removeAttribute("data-pad-animated");
    };
  }, [columnSlot]);

  return (
    <>
      {compact ? (
        <Popover open={popoverOpen} onOpenChange={setPopoverOpen}>
          <PopoverTrigger asChild>{trigger(popoverOpen)}</PopoverTrigger>
          <PopoverContent
            align="end"
            side="bottom"
            className="master-pad-card is-popover w-[272px] max-w-[calc(100vw-24px)] p-0"
          >
            {panel()}
          </PopoverContent>
        </Popover>
      ) : (
        trigger(cardOpen, handleToggleCard)
      )}

      {columnSlot &&
        createPortal(
          <AnimatePresence initial={false}>
            {showCard && (
              <motion.section
                key="card"
                className="master-pad-card floating-surface"
                aria-label={t("masterPad.button")}
                initial={reducedMotion ? false : { opacity: 0, scale: 0.97, y: -4 }}
                animate={{ opacity: 1, scale: 1, y: 0 }}
                exit={
                  reducedMotion ? undefined : { opacity: 0, scale: 0.97, y: -4 }
                }
                transition={quick}
              >
                {panel()}
              </motion.section>
            )}
          </AnimatePresence>,
          columnSlot,
        )}

      <RemoteDelegationDialog
        target={remoteTarget}
        onOpenChange={(open) => {
          if (!open) setRemoteTarget(null);
        }}
      />
    </>
  );
}

/**
 * Master's "在办" list. The top-bar trigger toggles a floating card rendered
 * into its own column beside the chat (never covering messages); on narrow
 * layouts the trigger opens the same list as a popover. Rows mirror the
 * sidebar topic rows and finished results are tidied away automatically.
 */
export function MasterTasksFloat({
  host,
  masterChatId,
  activeItems,
  doneItems,
  waitingCount,
  compact,
  compactTrigger = false,
  active = true,
  columnSlot,
  activeSideSessionId,
  onOpenSideItem,
  onMarkRead,
}: {
  host?: HostRuntime;
  masterChatId?: string;
  activeItems: PadTaskItem[];
  doneItems: PadTaskItem[];
  waitingCount: number;
  compact: boolean;
  compactTrigger?: boolean;
  active?: boolean;
  columnSlot: HTMLElement | null;
  activeSideSessionId?: string;
  onOpenSideItem?: (target: MasterSideOpenTarget) => void;
  onMarkRead?: (hostId: HostId, items: PadReadSessionMark[]) => void;
}) {
  if (!host) return null;
  return (
    <HostProvider host={host}>
      <MasterTasksFloatInner
        host={host}
        masterChatId={masterChatId}
        activeItems={activeItems}
        doneItems={doneItems}
        waitingCount={waitingCount}
        compact={compact}
        compactTrigger={compactTrigger}
        active={active}
        columnSlot={columnSlot}
        activeSideSessionId={activeSideSessionId}
        onOpenSideItem={onOpenSideItem}
        onMarkRead={onMarkRead}
      />
    </HostProvider>
  );
}
