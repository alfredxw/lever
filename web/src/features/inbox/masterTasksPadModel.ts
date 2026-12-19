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

export const MAX_DONE_ITEMS = 12;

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
}: {
  masterChatId?: string;
  overview?: Pick<Overview, "agents" | "conversations" | "runs" | "requests">;
  delegations?: ChatDelegations;
  pendingItems: readonly AttentionItem[];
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
    items.push({
      id: `topic:${topic.id}`,
      kind: "topic",
      title: topic.title || topic.preview || "Topic",
      status,
      detailStatus,
      sortTime: parseSortTime(
        topic.finishedAt || topic.messageAt || topic.createdAt,
      ),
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

    items.push({
      id: `deleg:${key}`,
      kind: "delegation",
      title: run.title || agentName,
      status,
      detailStatus,
      sortTime: runTimeById.get(run.runId) || order,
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
    .sort((a, b) => b.sortTime - a.sortTime)
    .slice(0, MAX_DONE_ITEMS);

  return {
    activeItems,
    doneItems,
    waitingCount: activeItems.filter((i) => i.status === "waiting").length,
  };
}
