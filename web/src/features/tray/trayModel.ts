import type {
  Agent,
  AttentionSummary,
  Chat,
  Conversation,
  Overview,
  Request,
  Run,
} from "../../api/types.gen.ts";
import type {
  NotificationTarget,
  TrayAttentionItem,
  TrayAttentionSnapshot,
  TrayOfflineHost,
  TrayRunningSnapshotItem,
} from "../../api/desktop.ts";
import type { WorkbenchOverview } from "../../components/workbench/workbenchOverview.ts";
import { effectiveDelegationVisibility } from "../agents/delegationPolicyModel.ts";
import {
  bindingModeOfAttentionItem,
  type AttentionItem,
  type UnifiedPendingResult,
} from "../inbox/attentionModel.ts";
import {
  isBatchCleanableItem,
  isRunningBlockerItem,
} from "../inbox/floatingStackModel.ts";

export type TrayTab = "pending" | "running" | "recent";

export interface TrayPendingItem {
  id: string;
  request: Request;
  agent?: Agent;
  title: string;
  subtitle: string;
  detail: string;
  createdAtMs: number;
  target: NotificationTarget;
}

export interface TrayRunningItem {
  id: string;
  sessionId: string;
  run: Run;
  agent?: Agent;
  title: string;
  subtitle: string;
  status: string;
  startedAtMs: number;
  target: NotificationTarget;
}

export interface TrayRecentItem {
  id: string;
  conversation: Conversation;
  agent?: Agent;
  title: string;
  preview: string;
  unread: boolean;
  failed: boolean;
  lastActivityMs: number;
  target: NotificationTarget;
}

export interface TrayActivity {
  pending: TrayPendingItem[];
  running: TrayRunningItem[];
  recent: TrayRecentItem[];
  unreadCount: number;
}

const ACTIVE_RUN_STATUSES = new Set([
  "starting",
  "running",
  "waiting_user",
  "cancelling",
  "unknown",
]);

function parseMs(iso?: string): number {
  if (!iso) return 0;
  const v = Date.parse(iso);
  return Number.isFinite(v) ? v : 0;
}

function conversationTitle(
  conv: Conversation | undefined,
  chat: Chat | undefined,
  fallback: string,
): string {
  const cTitle = conv?.title?.trim();
  if (cTitle) return cTitle;
  const chatTitle = chat?.title?.trim();
  if (chatTitle) return chatTitle;
  const preview = conv?.preview?.trim();
  if (preview) return preview;
  return fallback;
}

function targetForConversation(
  chatId: string,
  conv: Conversation | undefined,
  runId?: string,
  nodeId?: string,
): NotificationTarget {
  return {
    kind: "chat",
    chatId,
    topicId: conv?.kind === "topic" ? conv.id : undefined,
    runId,
    nodeId,
  };
}

function targetForAttentionItem(item: AttentionItem): NotificationTarget {
  const nodeId = item.isRemote ? item.hostId : undefined;
  if (item.kind === "pr_watch" && item.chatId) {
    return {
      kind: "chat",
      chatId: item.chatId,
      topicId: item.topicId,
      nodeId,
      prAlertId: item.prAlert?.id,
    };
  }
  return {
    kind: "inbox",
    nodeId,
    domain: item.domain,
    itemId: item.id,
    requestId: item.request?.id,
    scriptDecisionId: item.scriptDecision?.id,
    automationId: item.automationRun?.automationId || item.automationPlan?.id,
    taskId: item.issue?.id,
    prAlertId: item.prAlert?.id,
    chatId: item.chatId,
    topicId: item.topicId,
    runId: item.runId,
  };
}

export interface TrayHostOverviewSource {
  hostId: string;
  hostName: string;
  isRemote: boolean;
  online: boolean;
  overview?: WorkbenchOverview | Overview;
}

/**
 * Builds a lightweight cross-host TrayAttentionSnapshot directly from the Main
 * Window's already-computed UnifiedPendingResult & host overviews (zero extra
 * network polling).
 */
export function buildTrayAttentionSnapshot(params: {
  unified: UnifiedPendingResult;
  hosts: readonly TrayHostOverviewSource[];
  fallbackTitle?: string;
  nowMs?: number;
}): TrayAttentionSnapshot {
  const { unified, hosts, fallbackTitle = "Topic", nowMs = Date.now() } = params;
  const hostNameById = new Map<string, string>();
  for (const h of hosts) {
    hostNameById.set(h.hostId, h.hostName);
  }

  const pending: TrayAttentionItem[] = [];
  let onlinePending = 0;
  let offlineCachedPending = 0;
  let blockerCount = 0;
  let cleanableCount = 0;

  for (const item of unified.pending) {
    const mode = bindingModeOfAttentionItem(item);
    const blocking =
      isRunningBlockerItem(item) || mode === "decision" || mode === "recovery";
    const cleanable = isBatchCleanableItem(item);

    if (item.online) {
      onlinePending += 1;
      if (blocking) blockerCount += 1;
      if (cleanable) cleanableCount += 1;
    } else {
      offlineCachedPending += 1;
    }

    if (pending.length < 50) {
      const detail =
        item.request?.detail?.trim() ||
        item.scriptDecision?.body?.trim() ||
        item.prAlert?.logExcerpt?.trim() ||
        item.evidence?.[0]?.text?.trim() ||
        undefined;
      pending.push({
        id: item.id,
        hostId: item.hostId,
        hostName:
          item.nodeName || hostNameById.get(item.hostId) || (item.isRemote ? item.hostId : "Local"),
        isRemote: item.isRemote,
        online: item.online,
        canControl: item.canControl,
        domain: item.domain,
        kind: item.kind,
        blocking,
        cleanable,
        title: item.title,
        subtitle: item.subtitle || undefined,
        detail: detail ? detail.slice(0, 480) : undefined,
        agentId: item.agentId,
        agentName: item.agentName,
        chatId: item.chatId,
        sessionId: item.sessionId,
        topicId: item.topicId,
        runId: item.runId,
        requestId: item.request?.id,
        scriptDecisionId: item.scriptDecision?.id,
        automationId: item.automationRun?.automationId || item.automationPlan?.id,
        automationRunId: item.automationRun?.id,
        automationRunSequence:
          item.report?.sequence ?? item.automationRun?.execution?.resultSequence,
        issueId: item.issue?.id,
        prAlertId: item.prAlert?.id,
        prAlertKind: item.prAlert?.kind,
        workReason: item.workReason,
        hasLinkedIssues: (item.linkedIssues?.length ?? 0) > 0,
        url: item.prAlert?.url || item.issue?.externalUrl,
        allowOnce: Boolean(item.request?.allowOnce),
        hasQuestions:
          item.kind === "question"
            ? item.request
              ? (item.request.questions?.length ?? 0) > 0
              : undefined
            : (item.request?.questions?.length ?? 0) > 0,
        options: item.request?.options?.map((o) => ({
          id: o.id,
          name: o.name,
          allow: o.allow,
        })),
        createdAtMs: item.createdAtMs,
        target: targetForAttentionItem(item),
      });
    }
  }

  const running: TrayRunningSnapshotItem[] = [];
  for (const host of hosts) {
    if (host.isRemote && !host.online) continue;
    const ov = host.overview;
    if (!ov) continue;
    const agentsById = new Map<string, Agent>();
    for (const a of ov.agents) agentsById.set(a.id, a);
    const chatsById = new Map<string, Chat>();
    for (const c of ov.chats) chatsById.set(c.id, c);
    const convsById = new Map<string, Conversation>();
    for (const cv of ov.conversations) convsById.set(cv.id, cv);
    const showDelegations =
      effectiveDelegationVisibility(
        "delegationSettings" in ov ? ov.delegationSettings : undefined,
      ) === "running";

    const activeBySession = new Map<string, TrayRunningSnapshotItem>();
    for (const run of ov.runs) {
      if (!ACTIVE_RUN_STATUSES.has(run.status)) continue;
      if (run.quiet && run.status !== "waiting_user" && run.status !== "unknown") {
        if (!(showDelegations && run.localDelegation)) continue;
      }
      const sessionKey = run.sessionId || run.id;
      const conv = convsById.get(run.sessionId);
      const chat = chatsById.get(run.chatId);
      const agent = agentsById.get(run.agentId || conv?.agentId || chat?.agentId || "");
      const startedAtMs =
        ("startedAt" in run ? parseMs(run.startedAt) : 0) ||
        parseMs(run.createdAt);
      const existing = activeBySession.get(sessionKey);
      if (existing && existing.startedAtMs >= startedAtMs) continue;
      const rawInput = (
        ("input" in run ? run.input : "title" in run ? run.title : "") ?? ""
      )
        .trim()
        .replace(/\s+/g, " ");
      const title = conversationTitle(conv, chat, rawInput || fallbackTitle);
      const subtitle = rawInput && rawInput !== title ? rawInput : undefined;
      activeBySession.set(sessionKey, {
        id: `${host.hostId}:${run.id}`,
        hostId: host.hostId,
        hostName: host.hostName,
        isRemote: host.isRemote,
        sessionId: sessionKey,
        title,
        subtitle,
        agentId: agent?.id,
        agentName: agent?.name,
        status: run.status,
        startedAtMs,
        target: targetForConversation(
          run.chatId,
          conv,
          run.id,
          host.isRemote ? host.hostId : undefined,
        ),
      });
    }
    for (const item of activeBySession.values()) {
      running.push(item);
    }
  }
  running.sort((a, b) => b.startedAtMs - a.startedAtMs || a.id.localeCompare(b.id));

  const offlineHosts: TrayOfflineHost[] = unified.offlineHosts.map((h) => ({
    hostId: h.hostId,
    name: h.name,
    lastSyncedAt: h.lastSyncedAt,
    lastSeenAt: h.lastSeenAt,
    disconnectStage: h.disconnectStage,
    disconnectReason: h.disconnectReason,
    cachedPendingCount: h.cachedPendingCount,
  }));

  return {
    updatedAtMs: nowMs,
    counts: {
      totalPending: unified.pending.length,
      onlinePending,
      offlineCachedPending,
      blockerCount,
      cleanableCount,
      runningCount: running.length,
      offlineHostCount: offlineHosts.length,
    },
    offlineHosts,
    pending,
    running: running.slice(0, 24),
  };
}

/**
 * Converts backend GET /api/attention/summary into the unified TrayAttentionSnapshot
 * (used when the Main Window has not published a live snapshot yet).
 */
export function traySnapshotFromBackendSummary(
  summary: AttentionSummary,
): TrayAttentionSnapshot {
  const pending: TrayAttentionItem[] = (summary.pending ?? []).map((it) => {
    const nodeId = it.isRemote ? it.hostId : undefined;
    const target: NotificationTarget =
      it.kind === "pr_watch" && it.chatId
        ? {
            kind: "chat",
            chatId: it.chatId,
            topicId: it.topicId,
            nodeId,
            prAlertId: it.prAlertId,
          }
        : {
            kind: "inbox",
            nodeId,
            domain: it.domain,
            itemId: it.id,
            requestId: it.requestId,
            scriptDecisionId: it.scriptDecisionId,
            automationId: it.automationId,
            taskId: it.issueId,
            prAlertId: it.prAlertId,
            chatId: it.chatId,
            topicId: it.topicId,
            runId: it.runId,
          };
    return {
      id: it.id,
      hostId: it.hostId,
      hostName: it.hostName,
      isRemote: it.isRemote,
      online: it.online,
      canControl: it.canControl,
      domain: it.domain,
      kind: it.kind,
      blocking: it.blocking,
      cleanable: it.cleanable,
      title: it.title,
      subtitle: it.subtitle,
      detail: it.detail,
      agentId: it.agentId,
      agentName: it.agentName,
      chatId: it.chatId,
      sessionId: it.sessionId,
      topicId: it.topicId,
      runId: it.runId,
      requestId: it.requestId,
      scriptDecisionId: it.scriptDecisionId,
      automationId: it.automationId,
      automationRunId: it.automationRunId,
      automationRunSequence: it.automationRunSequence,
      issueId: it.issueId,
      prAlertId: it.prAlertId,
      prAlertKind: it.prAlertKind,
      workReason: it.workReason,
      hasLinkedIssues: it.hasLinkedIssues,
      url: it.url,
      allowOnce: Boolean(it.allowOnce),
      hasQuestions: it.hasQuestions,
      options: it.options?.map((o) => ({
        id: o.id,
        name: o.name,
        allow: o.allow,
      })),
      createdAtMs: parseMs(it.createdAt),
      target,
    };
  });

  const running: TrayRunningSnapshotItem[] = (summary.running ?? []).map((r) => ({
    id: r.id,
    hostId: r.hostId,
    hostName: r.hostName,
    isRemote: r.isRemote,
    sessionId: r.sessionId,
    title: r.title,
    subtitle: r.subtitle,
    agentId: r.agentId,
    agentName: r.agentName,
    status: r.status,
    startedAtMs: parseMs(r.startedAt),
    target: {
      kind: "chat",
      chatId: r.chatId,
      topicId: r.topicId,
      nodeId: r.isRemote ? r.hostId : undefined,
    },
  }));

  const offlineHosts: TrayOfflineHost[] = (summary.offlineHosts ?? []).map((h) => ({
    hostId: h.hostId,
    name: h.name,
    lastSyncedAt: h.lastSyncedAt,
    lastSeenAt: h.lastSeenAt,
    disconnectStage: h.disconnectStage,
    disconnectReason: h.disconnectReason,
    cachedPendingCount: h.cachedPendingCount,
  }));

  return {
    updatedAtMs: parseMs(summary.updatedAt) || Date.now(),
    counts: {
      totalPending: summary.counts.totalPending,
      onlinePending: summary.counts.onlinePending,
      offlineCachedPending: summary.counts.offlineCachedPending,
      blockerCount: summary.counts.blockerCount,
      cleanableCount: summary.counts.cleanableCount,
      runningCount: summary.counts.runningCount,
      offlineHostCount: summary.counts.offlineHostCount,
    },
    offlineHosts,
    pending,
    running,
  };
}

export function buildTrayActivity(
  overview: Overview | undefined,
  readCursors: Record<string, number>,
  fallbackTitle = "Topic",
): TrayActivity {
  if (!overview) {
    return { pending: [], running: [], recent: [], unreadCount: 0 };
  }

  const agentById = new Map<string, Agent>();
  for (const agent of overview.agents) agentById.set(agent.id, agent);

  const chatById = new Map<string, Chat>();
  for (const chat of overview.chats) chatById.set(chat.id, chat);

  const convById = new Map<string, Conversation>();
  for (const conv of overview.conversations) convById.set(conv.id, conv);

  const runById = new Map<string, Run>();
  for (const run of overview.runs) runById.set(run.id, run);

  const showDelegations =
    effectiveDelegationVisibility(overview.delegationSettings) === "running";

  // 1. Pending requests (oldest first so longest-waiting approval stays at top).
  const pending: TrayPendingItem[] = [];
  for (const request of overview.requests) {
    if (request.status !== "pending") continue;
    const conv = convById.get(request.sessionId);
    const chat = chatById.get(request.chatId);
    const run = runById.get(request.runId);
    const agentId = conv?.agentId || chat?.agentId || run?.agentId || "";
    const agent = agentById.get(agentId);
    const title = conversationTitle(conv, chat, fallbackTitle);
    const subtitle = request.title?.trim() || "";
    const detail = (request.detail ?? "").trim();
    const createdAtMs =
      parseMs(run?.startedAt) ||
      parseMs(run?.createdAt) ||
      parseMs(conv?.messageAt) ||
      parseMs(conv?.createdAt);
    pending.push({
      id: request.id,
      request,
      agent,
      title,
      subtitle,
      detail,
      createdAtMs,
      target: targetForConversation(request.chatId, conv, request.runId),
    });
  }
  pending.sort(
    (a, b) => a.createdAtMs - b.createdAtMs || a.id.localeCompare(b.id),
  );

  // 2. Active runs (deduplicated per session, stably ordered by start time so streaming never reorders rows).
  const activeBySession = new Map<string, TrayRunningItem>();
  for (const run of overview.runs) {
    if (!ACTIVE_RUN_STATUSES.has(run.status)) continue;
    if (run.quiet && run.status !== "waiting_user" && run.status !== "unknown") {
      if (!(showDelegations && run.localDelegation)) continue;
    }
    const sessionKey = run.sessionId || run.id;
    const conv = convById.get(run.sessionId);
    const chat = chatById.get(run.chatId);
    const agent = agentById.get(run.agentId || conv?.agentId || chat?.agentId || "");
    const startedAtMs = parseMs(run.startedAt) || parseMs(run.createdAt);
    const existing = activeBySession.get(sessionKey);
    if (existing && existing.startedAtMs >= startedAtMs) continue;
    const rawInput = (run.input ?? "").trim().replace(/\s+/g, " ");
    const title = conversationTitle(conv, chat, rawInput || fallbackTitle);
    const subtitle = rawInput && rawInput !== title ? rawInput : "";
    activeBySession.set(sessionKey, {
      id: run.id,
      sessionId: sessionKey,
      run,
      agent,
      title,
      subtitle,
      status: run.status,
      startedAtMs,
      target: targetForConversation(run.chatId, conv, run.id),
    });
  }
  const running = Array.from(activeBySession.values()).sort(
    (a, b) => b.startedAtMs - a.startedAtMs || a.id.localeCompare(b.id),
  );

  // Latest run per session to detect failures in recent items.
  const latestRunBySession = new Map<string, Run>();
  for (const run of overview.runs) {
    if (!run.sessionId || run.superseded) continue;
    const prev = latestRunBySession.get(run.sessionId);
    if (!prev || parseMs(run.createdAt) >= parseMs(prev.createdAt)) {
      latestRunBySession.set(run.sessionId, run);
    }
  }

  // 3. Recent conversations (unread first, then newest activity; excludes currently running unless unread).
  const recent: TrayRecentItem[] = [];
  let unreadCount = 0;
  for (const conv of overview.conversations) {
    if (conv.backgroundOnly) continue;
    const chat = chatById.get(conv.chatId);
    const agent = agentById.get(conv.agentId || chat?.agentId || "");
    const effectiveRead = Math.max(
      conv.readSequence ?? 0,
      readCursors[conv.id] ?? 0,
    );
    const unread = conv.unreadSequence > effectiveRead;
    if (unread) unreadCount += 1;
    const isRunning = activeBySession.has(conv.id);
    if (isRunning && !unread) continue;
    const lastActivityMs = Math.max(
      parseMs(conv.finishedAt),
      parseMs(conv.messageAt),
      parseMs(conv.createdAt),
    );
    if (lastActivityMs === 0 && !unread) continue;
    const latestRun = latestRunBySession.get(conv.id);
    const title = conversationTitle(conv, chat, fallbackTitle);
    const preview = (conv.preview ?? "").trim();
    recent.push({
      id: conv.id,
      conversation: conv,
      agent,
      title,
      preview: preview === title ? "" : preview,
      unread,
      failed: latestRun?.status === "failed",
      lastActivityMs,
      target: targetForConversation(conv.chatId, conv, latestRun?.id),
    });
  }
  recent.sort((a, b) => {
    if (a.unread !== b.unread) return a.unread ? -1 : 1;
    return b.lastActivityMs - a.lastActivityMs || a.id.localeCompare(b.id);
  });

  return {
    pending,
    running,
    recent: recent.slice(0, 12),
    unreadCount,
  };
}

export function pickDefaultTrayTab(activity: TrayActivity): TrayTab {
  if (activity.pending.length > 0) return "pending";
  if (activity.running.length > 0) return "running";
  return "recent";
}

export function pickDefaultTrayTabForSnapshot(
  snapshot: TrayAttentionSnapshot | null,
  fallbackActivity: TrayActivity,
): TrayTab {
  if (snapshot) {
    if (snapshot.counts.totalPending > 0 || snapshot.counts.offlineHostCount > 0) {
      return "pending";
    }
    if (snapshot.counts.runningCount > 0) return "running";
    return "recent";
  }
  return pickDefaultTrayTab(fallbackActivity);
}

export function pickDefaultDispatchAgent(
  agents: readonly Agent[],
  storedAgentId: string | null | undefined,
): Agent | undefined {
  const active = agents.filter((agent) => !agent.archived);
  if (!active.length) return undefined;
  if (storedAgentId) {
    const matched = active.find((agent) => agent.id === storedAgentId);
    if (matched) return matched;
  }
  return active[0];
}

export function formatRelativeElapsed(
  timestampMs: number,
  nowMs: number,
  zh: boolean,
): string {
  if (!timestampMs || timestampMs <= 0) return "";
  const deltaSec = Math.max(0, Math.floor((nowMs - timestampMs) / 1000));
  if (deltaSec < 60) return zh ? `${deltaSec}秒` : `${deltaSec}s`;
  const mins = Math.floor(deltaSec / 60);
  if (mins < 60) return zh ? `${mins}分` : `${mins}m`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return zh ? `${hours}时` : `${hours}h`;
  const days = Math.floor(hours / 24);
  return zh ? `${days}天` : `${days}d`;
}
