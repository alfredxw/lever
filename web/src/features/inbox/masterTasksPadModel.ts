import type {
  Agent,
  ChatDelegations,
  Conversation,
  DelegatedRun,
  Overview,
  Request,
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
  /** Finished output the user has not viewed yet. Always false while live. */
  unread: boolean;
  chatId: string;
  sessionId: string;
  runId?: string;
  agentId: string;
  agent?: Agent;
  agentName?: string;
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
  overview?: Pick<Overview, "agents" | "conversations" | "runs" | "requests">;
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
  const isUnread = (conversation: Conversation) =>
    conversation.unreadSequence >
    Math.max(readCursors?.[conversation.id] ?? 0, conversation.readSequence ?? 0);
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
    items.push({
      id: `topic:${topic.id}`,
      kind: "topic",
      title: topic.title || topic.preview || "Topic",
      status,
      detailStatus,
      sortTime,
      doneAt: done ? sortTime : 0,
      unread: done && isUnread(topic),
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
    const targetAgent = !isRemote ? agentsById.get(run.agentId) : undefined;
    const agentName = targetAgent?.name ?? run.agentName ?? run.agentId;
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
    const doneAt = done
      ? parseSortTime(session?.finishedAt) || runTimeById.get(run.runId) || 0
      : 0;
    // Remote results have no local read cursor, so they stay unread until
    // the user opens them from the pad.
    const unread = done && (session ? isUnread(session) : isRemote);

    items.push({
      id: `deleg:${key}`,
      kind: "delegation",
      title: run.title || agentName,
      status,
      detailStatus,
      sortTime: runTimeById.get(run.runId) || order,
      doneAt,
      unread,
      chatId: run.chatId,
      sessionId: run.sessionId,
      runId: run.runId,
      agentId: run.agentId,
      agent: targetAgent,
      agentName,
      remoteDeviceName: isRemote ? run.deviceName || run.deviceId : undefined,
      remoteTarget: isRemote
        ? {
            remoteRowId: run.remoteRowId,
            hubId: run.hubId ?? "",
            spaceId: run.spaceId ?? "",
            deviceId: run.deviceId ?? "",
            deviceName: run.deviceName || run.deviceId || "",
            agentName,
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
    const clearAt = Math.max(item.doneAt, touchedAt) + PAD_READ_GRACE_MS;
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
