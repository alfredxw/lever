import type {
  Agent,
  ChatDelegations,
  Conversation,
  DelegatedRun,
  Overview,
  Request,
  Run,
} from "../../api/types.gen.ts";
import { isBackgroundTopic } from "../chat/backgroundTopics.ts";
import type { AttentionItem } from "./attentionModel.ts";

export type PadTaskStatus = "waiting" | "running" | "done";

export type PadTaskDetailStatus =
  | "approval"
  | "waiting_reply"
  | "needs_check"
  | "running"
  | "queued"
  | "paused"
  | "done";

export interface PadRemoteTarget {
  remoteRowId?: string;
  hubId: string;
  spaceId: string;
  deviceId: string;
  deviceName: string;
  agentName: string;
  chatId: string;
  sessionId?: string;
  title: string;
  status: string;
}

export interface PadTaskItem {
  id: string;
  kind: "topic" | "delegation";
  title: string;
  status: PadTaskStatus;
  detailStatus: PadTaskDetailStatus;
  sortTime: number;
  /** Epoch ms when the item finished; 0 while live or when unknown. */
  doneAt: number;
  /** Epoch ms when the finished output was read or receipted; 0 when unread or unknown. */
  readAt?: number;
  /** Finished output the user has not viewed yet. Always false while live. */
  unread: boolean;
  /** Session unread cursor on this host (used for batch mark-read). */
  unreadSequence?: number;
  /** Explicit manual unread marker on this host, if any. */
  manualUnreadSequence?: number;
  chatId: string;
  sessionId: string;
  runId?: string;
  agentId: string;
  agent?: Agent;
  agentName?: string;
  subagent?: boolean;
  subagentModel?: string;
  remoteDeviceName?: string;
  remoteTarget?: PadRemoteTarget;
  autoCreated?: boolean;
  directApprovalRequest?: Request;
  isRemoteApproval?: boolean;
  remoteRowId?: string;
  attentionItem?: AttentionItem;
}

export const MAX_DONE_ITEMS = 30;

const LIVE_STATUS_RANK: Record<string, number> = {
  waiting_user: 5,
  running: 4,
  starting: 4,
  cancelling: 4,
  unknown: 3,
  paused: 2,
  queued: 1,
};

function parseSortTime(ts?: string): number {
  if (!ts) return 0;
  const parsed = Date.parse(ts);
  return Number.isFinite(parsed) ? parsed : 0;
}

function classifyExecutionState(
  liveStatus: string,
  pendingReq?: Request,
): { status: PadTaskStatus; detailStatus: PadTaskDetailStatus } {
  if (liveStatus === "waiting_user" || Boolean(pendingReq)) {
    return {
      status: "waiting",
      detailStatus:
        pendingReq?.kind === "approval" ? "approval" : "waiting_reply",
    };
  }
  if (liveStatus === "unknown") {
    return { status: "waiting", detailStatus: "needs_check" };
  }
  if (
    liveStatus === "running" ||
    liveStatus === "starting" ||
    liveStatus === "cancelling"
  ) {
    return { status: "running", detailStatus: "running" };
  }
  if (liveStatus === "queued") {
    return { status: "running", detailStatus: "queued" };
  }
  if (liveStatus === "paused") {
    return { status: "running", detailStatus: "paused" };
  }
  return { status: "done", detailStatus: "done" };
}

export function selectMasterPadItems({
  masterChatId,
  overview,
  delegations,
  pendingItems,
  readCursors,
}: {
  masterChatId?: string;
  overview?: Pick<Overview, "agents" | "conversations" | "requests"> & {
    runs: readonly Pick<
      Run,
      "id" | "sessionId" | "status" | "createdAt" | "startedAt" | "finishedAt"
    >[];
  };
  delegations?: ChatDelegations;
  pendingItems: readonly AttentionItem[];
  readCursors?: Readonly<Record<string, number>>;
}): {
  activeItems: PadTaskItem[];
  doneItems: PadTaskItem[];
  waitingCount: number;
} {
  if (!masterChatId || !overview) {
    return { activeItems: [], doneItems: [], waitingCount: 0 };
  }

  const agentsById = new Map<string, Agent>(
    overview.agents.map((a) => [a.id, a]),
  );
  const conversationsById = new Map<string, Conversation>(
    overview.conversations.map((c) => [c.id, c]),
  );
  const isUnread = (conversation: Conversation) => {
    const effectiveRead = Math.max(
      readCursors?.[conversation.id] ?? 0,
      conversation.readSequence ?? 0,
    );
    if (conversation.unreadSequence > effectiveRead) return true;
    const manual = conversation.manualUnreadSequence ?? 0;
    return manual > 0 && manual >= conversation.unreadSequence;
  };
  const activeRunBySession = new Map<string, string>();
  const runTimeById = new Map<string, number>();
  const runSessionById = new Map<string, string>();

  for (const run of overview.runs) {
    runSessionById.set(run.id, run.sessionId);
    runTimeById.set(
      run.id,
      parseSortTime(run.finishedAt || run.startedAt || run.createdAt),
    );
    const rank = LIVE_STATUS_RANK[run.status] ?? 0;
    if (rank > 0) {
      const prev = activeRunBySession.get(run.sessionId);
      const prevRank = prev ? (LIVE_STATUS_RANK[prev] ?? 0) : 0;
      if (rank >= prevRank) {
        activeRunBySession.set(run.sessionId, run.status);
      }
    }
  }

  const pendingReqByRun = new Map<string, Request>();
  const pendingReqBySession = new Map<string, Request>();
  const preferRequest = (existing: Request | undefined, next: Request) =>
    !existing || (existing.kind !== "approval" && next.kind === "approval");

  for (const req of overview.requests) {
    if (req.status !== "pending") continue;
    if (req.runId && preferRequest(pendingReqByRun.get(req.runId), req)) {
      pendingReqByRun.set(req.runId, req);
    }
    const reqSessionId = req.sessionId || runSessionById.get(req.runId);
    if (
      reqSessionId &&
      preferRequest(pendingReqBySession.get(reqSessionId), req)
    ) {
      pendingReqBySession.set(reqSessionId, req);
    }
  }

  const attentionBySession = new Map<string, AttentionItem>();
  for (const item of pendingItems) {
    if (item.sessionId && !attentionBySession.has(item.sessionId)) {
      attentionBySession.set(item.sessionId, item);
    }
  }

  const items: PadTaskItem[] = [];

  // 1. Master self sub-topics in the canonical Master chat.
  // Strict execution invariant: only genuinely unfinished runs or pending
  // requests count as active ("在办 / 进行中"). Finished topics always belong
  // under Completed regardless of unread/pin/clear state.
  const topics: Conversation[] = overview.conversations.filter(
    (c) => c.chatId === masterChatId && c.kind === "topic",
  );
  for (const topic of topics) {
    const liveStatus = activeRunBySession.get(topic.id) ?? "";
    const pendingReq = pendingReqBySession.get(topic.id);
    if (topic.backgroundOnly && !liveStatus && !pendingReq) {
      continue;
    }
    const attn = attentionBySession.get(topic.id);
    const { status, detailStatus } = classifyExecutionState(
      liveStatus,
      pendingReq,
    );
    const sortTime = parseSortTime(
      topic.finishedAt || topic.messageAt || topic.createdAt,
    );
    const done = status === "done";
    const unread = done && isUnread(topic);
    items.push({
      id: `topic:${topic.id}`,
      kind: "topic",
      title: topic.title || topic.preview || "Topic",
      status,
      detailStatus,
      sortTime,
      doneAt: done ? sortTime : 0,
      readAt: done && !unread ? (topic.readAt ?? 0) : 0,
      unread,
      unreadSequence: topic.unreadSequence,
      manualUnreadSequence: topic.manualUnreadSequence,
      chatId: topic.chatId,
      sessionId: topic.id,
      agentId: topic.agentId,
      directApprovalRequest:
        pendingReq?.kind === "approval" ? pendingReq : undefined,
      attentionItem: attn,
    });
  }

  // 2. Outgoing delegated runs (local & remote) spawned from Master chat.
  const listedTopics = new Set(items.map((item) => item.sessionId));
  const delegByKey = new Map<string, { run: DelegatedRun; order: number }>();
  const outgoingMap = delegations?.outgoing ?? {};
  let seq = 0;
  for (const runs of Object.values(outgoingMap)) {
    for (const run of runs) {
      if (isBackgroundTopic(run, masterChatId) && listedTopics.has(run.sessionId)) {
        continue;
      }
      seq += 1;
      const key =
        run.delegationId || run.remoteRowId || run.sessionId || run.runId;
      const prev = delegByKey.get(key);
      const turn = run.turn ?? 1;
      const prevTurn = prev?.run.turn ?? 0;
      if (!prev || turn >= prevTurn) {
        delegByKey.set(key, { run, order: seq });
      }
    }
  }
  for (const [key, { run, order }] of delegByKey) {
    const isRemote = Boolean(run.deviceId);
    const isSubagent = Boolean(run.subagent);
    const targetAgent =
      !isRemote && !isSubagent ? agentsById.get(run.agentId) : undefined;
    const agentName = isSubagent
      ? run.model || run.agentName || undefined
      : (targetAgent?.name ?? run.agentName ?? run.agentId);
    const liveStatus =
      (!isRemote ? activeRunBySession.get(run.sessionId) : undefined) ??
      run.status;
    const remoteReq = run.remoteRequests?.find((r) => r.status === "pending");
    const localReq =
      pendingReqByRun.get(run.runId) ?? pendingReqBySession.get(run.sessionId);
    const req = isRemote ? remoteReq : localReq;
    const attn = attentionBySession.get(run.sessionId);

    const { status, detailStatus } = classifyExecutionState(liveStatus, req);
    const done = status === "done";
    const session = !isRemote ? conversationsById.get(run.sessionId) : undefined;
    const receiptAt = parseSortTime(run.receiptCompletedAt);
    const doneAt = done
      ? parseSortTime(session?.finishedAt) ||
        runTimeById.get(run.runId) ||
        receiptAt ||
        0
      : 0;
    // Remote results have no local read cursor; once Master's receipt turn
    // completes they are treated as acknowledged, otherwise they stay unread
    // until the user opens them from the pad.
    const unread =
      done && (session ? isUnread(session) : isRemote && receiptAt === 0);
    const readAt =
      done && !unread ? Math.max(session?.readAt ?? 0, receiptAt) : 0;

    items.push({
      id: `deleg:${key}`,
      kind: "delegation",
      title: run.title || agentName || run.agentId,
      status,
      detailStatus,
      sortTime: runTimeById.get(run.runId) || order,
      doneAt,
      readAt,
      unread,
      unreadSequence: session?.unreadSequence,
      manualUnreadSequence: session?.manualUnreadSequence,
      chatId: run.chatId,
      sessionId: run.sessionId,
      runId: run.runId,
      agentId: run.agentId,
      agent: targetAgent,
      agentName,
      subagent: isSubagent || undefined,
      subagentModel: isSubagent ? run.model || undefined : undefined,
      remoteDeviceName: isRemote ? run.deviceName || run.deviceId : undefined,
      remoteTarget: isRemote
        ? {
            remoteRowId: run.remoteRowId,
            hubId: run.hubId ?? "",
            spaceId: run.spaceId ?? "",
            deviceId: run.deviceId ?? "",
            deviceName: run.deviceName || run.deviceId || "",
            agentName: agentName ?? run.agentId,
            chatId: run.chatId,
            sessionId: run.sessionId,
            title: run.title,
            status: run.status,
          }
        : undefined,
      directApprovalRequest: req?.kind === "approval" ? req : undefined,
      isRemoteApproval: isRemote,
      remoteRowId: run.remoteRowId,
      attentionItem: attn,
    });
  }

  const priority: Record<PadTaskStatus, number> = {
    waiting: 0,
    running: 1,
    done: 2,
  };

  const activeItems = items
    .filter((item) => item.status !== "done")
    .sort(
      (a, b) =>
        priority[a.status] - priority[b.status] || b.sortTime - a.sortTime,
    );

  const doneItems = items
    .filter((item) => item.status === "done")
    .sort(
      (a, b) => (b.doneAt || b.sortTime) - (a.doneAt || a.sortTime),
    )
    .slice(0, MAX_DONE_ITEMS);

  return {
    activeItems,
    doneItems,
    waitingCount: activeItems.filter((i) => i.status === "waiting").length,
  };
}

export interface MasterSidebarSummary {
  activeTopics: PadTaskItem[];
  activeDelegations: PadTaskItem[];
  waitingItems: PadTaskItem[];
  unreadDoneItems: PadTaskItem[];
  visibleItems: PadTaskItem[];
  topicVisibleCount: number;
  delegationVisibleCount: number;
  /** Up to 2 distinct active delegation leads for the mini avatar stack. */
  avatarLeads: PadTaskItem[];
  hasActive: boolean;
  hasWaiting: boolean;
  hasPopoverItems: boolean;
}

export interface PadReadSessionMark {
  id: string;
  unreadSequence: number;
  manualUnreadSequence?: number;
}

export interface PadReadBatch {
  sessions: PadReadSessionMark[];
  touchIds: string[];
}

/**
 * Splits unread finished items into host-side session read marks and local-only
 * remote acknowledgement IDs so one-click "Mark all read" clears both cleanly.
 */
export function collectMasterPadReadBatch(
  items: readonly PadTaskItem[],
): PadReadBatch {
  const sessions: PadReadSessionMark[] = [];
  const seenSessions = new Set<string>();
  const touchIds: string[] = [];
  const seenTouches = new Set<string>();

  for (const item of items) {
    if (!item.unread) continue;
    if (item.remoteTarget) {
      if (!seenTouches.has(item.id)) {
        seenTouches.add(item.id);
        touchIds.push(item.id);
      }
      continue;
    }
    if (!item.sessionId || seenSessions.has(item.sessionId)) continue;
    const unreadSequence = item.unreadSequence ?? 0;
    const manualUnreadSequence = item.manualUnreadSequence ?? 0;
    if (unreadSequence <= 0 && manualUnreadSequence <= 0) continue;
    seenSessions.add(item.sessionId);
    sessions.push({
      id: item.sessionId,
      unreadSequence,
      ...(manualUnreadSequence > 0 ? { manualUnreadSequence } : {}),
    });
  }

  return { sessions, touchIds };
}

export function summarizeMasterSidebar(
  activeItems: readonly PadTaskItem[],
  doneItems: readonly PadTaskItem[],
  touched?: Readonly<Record<string, number>>,
): MasterSidebarSummary {
  const activeTopics = activeItems.filter((item) => item.kind === "topic");
  const activeDelegations = activeItems.filter(
    (item) => item.kind === "delegation",
  );
  const waitingItems = activeItems.filter((item) => item.status === "waiting");
  const unreadDoneItems = doneItems.filter((item) => {
    if (!item.unread) return false;
    if (item.remoteTarget && touched) {
      const touchedAt = touched[item.id] ?? 0;
      if (touchedAt > 0 && touchedAt >= item.doneAt) return false;
    }
    return true;
  });
  const visibleItems = [...activeItems, ...unreadDoneItems];
  const topicVisibleCount = visibleItems.filter(
    (item) => item.kind === "topic",
  ).length;
  const delegationVisibleCount = visibleItems.filter(
    (item) => item.kind === "delegation",
  ).length;

  const avatarLeads: PadTaskItem[] = [];
  const seen = new Set<string>();
  for (const item of activeDelegations) {
    const key = item.agent
      ? `agent:${item.agent.id}`
      : item.remoteDeviceName
        ? `remote:${item.remoteDeviceName}:${item.agentName ?? ""}`
        : item.subagent
          ? `subagent:${item.subagentModel ?? "default"}`
          : `other:${item.agentName ?? item.id}`;
    if (seen.has(key)) continue;
    seen.add(key);
    avatarLeads.push(item);
    if (avatarLeads.length >= 2) break;
  }

  return {
    activeTopics,
    activeDelegations,
    waitingItems,
    unreadDoneItems,
    visibleItems,
    topicVisibleCount,
    delegationVisibleCount,
    avatarLeads,
    hasActive: activeItems.length > 0,
    hasWaiting: waitingItems.length > 0,
    hasPopoverItems: visibleItems.length > 0,
  };
}

/** Viewed results stay this long after the user leaves them. */
export const PAD_READ_GRACE_MS = 10 * 60 * 1000;
/** Viewed results dim with an hourglass during the final stretch. */
export const PAD_READ_WARNING_MS = 3 * 60 * 1000;
/** Unviewed results are kept for a day before they are tidied away. */
export const PAD_UNREAD_TTL_MS = 24 * 60 * 60 * 1000;

export type PadRowPhase =
  | "live"
  | "open"
  | "unread"
  | "read"
  | "warning";

export interface PadVisibleRow {
  item: PadTaskItem;
  phase: PadRowPhase;
  /** Remaining time before a viewed result is tidied away. */
  remainingMs?: number;
}

export interface PadClearedRow {
  item: PadTaskItem;
  clearedAt: number;
}

/**
 * Splits pad items into the visible list and the automatically tidied history.
 * Live work and the result currently open beside Master are always kept.
 * Results stay until viewed (up to a day); viewed results leave a short grace
 * period after the user last touched them. Purely derived, so nothing needs to
 * be cleared by hand or stored besides local view touches.
 */
export function arrangeMasterPad({
  activeItems,
  doneItems,
  nowMs,
  openSessionId,
  touched,
}: {
  activeItems: readonly PadTaskItem[];
  doneItems: readonly PadTaskItem[];
  nowMs: number;
  openSessionId?: string;
  touched: Readonly<Record<string, number>>;
}): { visible: PadVisibleRow[]; cleared: PadClearedRow[] } {
  const visible: PadVisibleRow[] = activeItems.map((item) => ({
    item,
    phase: "live",
  }));
  const cleared: PadClearedRow[] = [];

  for (const item of doneItems) {
    if (openSessionId && item.sessionId === openSessionId) {
      visible.push({ item, phase: "open" });
      continue;
    }
    const touchedAt = touched[item.id] ?? 0;
    const viewed = !item.unread || (touchedAt > 0 && touchedAt >= item.doneAt);
    if (!viewed) {
      const clearAt = item.doneAt > 0 ? item.doneAt + PAD_UNREAD_TTL_MS : 0;
      if (clearAt > 0 && nowMs >= clearAt) {
        cleared.push({ item, clearedAt: clearAt });
      } else {
        visible.push({ item, phase: "unread" });
      }
      continue;
    }
    const clearAt =
      Math.max(item.doneAt, item.readAt ?? 0, touchedAt) + PAD_READ_GRACE_MS;
    const remainingMs = clearAt - nowMs;
    if (remainingMs <= 0) {
      cleared.push({ item, clearedAt: clearAt });
    } else {
      visible.push({
        item,
        phase: remainingMs <= PAD_READ_WARNING_MS ? "warning" : "read",
        remainingMs,
      });
    }
  }

  cleared.sort((a, b) => b.clearedAt - a.clearedAt);
  return { visible, cleared };
}

/** Earliest future moment at which a visible row changes phase. */
export function nextPadPhaseChangeAt(
  rows: readonly PadVisibleRow[],
  nowMs: number,
): number | undefined {
  let next: number | undefined;
  const consider = (at: number) => {
    if (at > nowMs && (next === undefined || at < next)) next = at;
  };
  for (const row of rows) {
    if (row.phase === "read" && row.remainingMs !== undefined) {
      consider(nowMs + row.remainingMs - PAD_READ_WARNING_MS);
    } else if (row.phase === "warning" && row.remainingMs !== undefined) {
      consider(nowMs + row.remainingMs);
    } else if (row.phase === "unread" && row.item.doneAt > 0) {
      consider(row.item.doneAt + PAD_UNREAD_TTL_MS);
    }
  }
  return next;
}

export interface MasterPadOpenState {
  /** Persisted user preference when the pad has visible rows. */
  storedExpanded: boolean;
  /** Transient manual open state when the pad has no visible rows. */
  emptyExpanded: boolean;
}

/**
 * Whether the non-compact floating card should be open.
 * Empty pads stay collapsed until explicitly opened by the user so an empty
 * floating card never covers the chat column by default.
 */
export function isMasterPadCardOpen(
  state: MasterPadOpenState,
  hasRows: boolean,
): boolean {
  return hasRows ? state.storedExpanded : state.emptyExpanded;
}

/**
 * Toggles the non-compact floating card. Toggling while empty never overwrites
 * the user's persisted preference for populated pads.
 */
export function toggleMasterPadOpen(
  state: MasterPadOpenState,
  hasRows: boolean,
): { next: MasterPadOpenState; persistExpanded?: boolean } {
  if (hasRows) {
    const storedExpanded = !state.storedExpanded;
    return {
      next: { storedExpanded, emptyExpanded: false },
      persistExpanded: storedExpanded,
    };
  }
  return {
    next: { ...state, emptyExpanded: !state.emptyExpanded },
  };
}

/**
 * Reconciles open state when `hasRows` flips between empty and populated:
 * - Empty -> populated while the user explicitly had the empty card open keeps
 *   the card open seamlessly and clears the transient empty flag.
 * - Populated -> empty folds the floating card back into the permanent top-bar
 *   trigger without changing the saved populated preference.
 */
export function reconcileMasterPadOpenOnRowsChange(
  state: MasterPadOpenState,
  prevHasRows: boolean,
  nextHasRows: boolean,
): { next: MasterPadOpenState; persistExpanded?: boolean } {
  if (prevHasRows === nextHasRows) return { next: state };
  if (nextHasRows) {
    if (state.emptyExpanded) {
      return {
        next: { storedExpanded: true, emptyExpanded: false },
        persistExpanded: state.storedExpanded ? undefined : true,
      };
    }
    return { next: state };
  }
  return { next: { ...state, emptyExpanded: false } };
}
