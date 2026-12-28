import type {
  Agent,
  Automation,
  AutomationChangeSummary,
  AutomationPullRequest,
  AutomationRun,
  Chat,
  Conversation,
  Issue,
  MessageQuote,
  Overview,
  PRWatchAlert,
  Request,
  ScriptDecision,
} from "../../api/types.gen.ts";
import type { NodeDescriptor } from "../../api/hub.gen.ts";
import type { NodeOverview } from "../nodes/nodes.ts";
import type { WorkbenchOverview } from "../../components/workbench/workbenchOverview.ts";

import { notifyPolicyOf } from "../automations/automationAttention.ts";
import { formatForgeSourceLabel } from "../diff/prWatchModel.ts";

export type AttentionDomain = "agent" | "automation" | "works";

export type AttentionBindingMode =
  | "decision"
  | "read"
  | "recovery"
  | "board_state";

export type AttentionItemKind =
  | "approval"
  | "question"
  | "script"
  | "automation_run"
  | "work_item"
  | "pr_watch";

export function bindingModeOfAttentionItem(
  item: Pick<
    AttentionItem,
    "kind" | "automationRun" | "effectiveStatus" | "linkedIssues" | "evidence"
  >,
): AttentionBindingMode {
  if (
    item.kind === "approval" ||
    item.kind === "question" ||
    item.kind === "script" ||
    item.kind === "pr_watch"
  ) {
    return "decision";
  }
  if (item.kind === "work_item") {
    return "board_state";
  }
  const status = item.effectiveStatus || item.automationRun?.status;
  if (
    item.automationRun?.pendingNotificationRunId ||
    status === "waiting_user"
  ) {
    return "decision";
  }
  const hasErrorEvidence = Boolean(
    item.evidence?.some((e) => e.source === "Error" && e.text.trim()),
  );
  if (status === "failed" || hasErrorEvidence) {
    return "recovery";
  }
  if ((item.linkedIssues?.length ?? 0) > 0) {
    return "board_state";
  }
  return "read";
}

export function isProtectedAttentionSessionItem(
  item: Pick<
    AttentionItem,
    "kind" | "automationRun" | "effectiveStatus" | "linkedIssues" | "evidence"
  >,
): boolean {
  const mode = bindingModeOfAttentionItem(item);
  return mode === "decision" || mode === "recovery";
}

export type WorkPendingReason =
  | "triage"
  | "deadline"
  | "review"
  | "attention"
  | "snoozed_ended";

export interface AttentionEvidence {
  source: string;
  text: string;
}

export interface AttentionItem {
  id: string;
  hostId: string;
  domain: AttentionDomain;
  kind: AttentionItemKind;
  title: string;
  subtitle: string;
  sourceLabel?: string;
  agent?: Agent;
  agentId?: string;
  agentName: string;
  topicTitle: string;
  nodeId?: string;
  nodeName?: string;
  node?: NodeDescriptor;
  isRemote: boolean;
  online: boolean;
  canControl: boolean;
  createdAtMs: number;
  request?: Request;
  scriptDecision?: ScriptDecision;
  prAlert?: PRWatchAlert;
  automationRun?: AutomationRun;
  automationPlan?: Automation;
  linkedIssues?: Issue[];
  scopePath?: string;
  durationMs?: number;
  effectiveStatus?: string;
  followUpCount?: number;
  topicUpdated?: boolean;
  report?: { id: string; runId: string; sequence: number };
  issue?: Issue;
  workReason?: WorkPendingReason;
  snoozedUntil?: number;
  evidence?: AttentionEvidence[];
  pullRequests?: AutomationPullRequest[];
  changeSummary?: AutomationChangeSummary;
  chatId?: string;
  sessionId?: string;
  topicId?: string;
  runId?: string;
}

export interface ResolvedAttentionEntry {
  id: string;
  hostId?: string;
  domain?: AttentionDomain;
  kind: AttentionItemKind;
  title: string;
  agent?: Agent;
  agentId?: string;
  agentName: string;
  topicTitle: string;
  nodeId?: string;
  nodeName?: string;
  isRemote: boolean;
  summary: string;
  tuning?: { sent: boolean; detail: string };
  resolvedAtMs?: number;
  report?: AttentionItem["report"];
  chatId?: string;
  sessionId?: string;
  topicId?: string;
}

export interface OfflineHostAttentionInfo {
  hostId: string;
  name: string;
  platform?: string;
  lastSyncedAt?: string;
  lastSeenAt?: string;
  accessMode?: string;
  route?: string;
  lastRoute?: string;
  reconnecting?: boolean;
  canWakeSsh?: boolean;
  disconnectStage?: string;
  disconnectReason?: string;
  cachedPendingCount: number;
}

export interface AttentionHostSource {
  hostId: string;
  overview?: WorkbenchOverview | Overview;
  node?: NodeDescriptor;
  route?: string;
  reconnecting?: boolean;
  nodeDiagnostics?: {
    lastSyncedAt?: string;
    lastSeenAt?: string;
    accessMode?: string;
    lastRoute?: string;
    canWakeSsh?: boolean;
    disconnectStage?: string;
    disconnectReason?: string;
  };
  isRemote: boolean;
  scriptDecisions?: readonly ScriptDecision[];
  prAlerts?: readonly PRWatchAlert[];
  automations?: readonly Automation[];
  automationRuns?: readonly AutomationRun[];
  issues?: readonly Issue[];
  readCursors?: Readonly<Record<string, number>>;
  clearedCursors?: Readonly<Record<string, number>>;
  pinnedSessionIds?: ReadonlySet<string>;
}

export interface SecretaryAgentMatch {
  hostId: string;
  agent: Agent;
  isRemote: boolean;
}

export interface AttentionDomainCounts {
  agent: number;
  automation: number;
  works: number;
  total: number;
}

export interface UnifiedPendingResult {
  pending: AttentionItem[];
  readReports: AttentionItem[];
  snoozed: AttentionItem[];
  offlineHosts: OfflineHostAttentionInfo[];
  domainCounts: AttentionDomainCounts;
  activeSessionKeys: ReadonlySet<string>;
}

export type RemoteNodeSnapshot = NodeOverview & {
  route?: string;
  rttMs?: number;
};

const STARTER_AVATAR_PRESET = "lever";
const DEADLINE_SOON_MS = 24 * 60 * 60 * 1000;

function parseMs(raw?: string): number {
  if (!raw) return 0;
  const parsed = Date.parse(raw);
  return Number.isFinite(parsed) ? parsed : 0;
}

function resolveTopicTitle(
  conv: Conversation | undefined,
  chat: Chat | undefined,
  fallbackTopic: string,
): string {
  const title = conv?.title?.trim() || chat?.title?.trim();
  if (title) return title;
  return fallbackTopic;
}

function canControlNode(node?: NodeDescriptor): boolean {
  if (!node) return true;
  if (!node.online || node.draining) return false;
  if (node.canControl === false) return false;
  return true;
}

export function isStarterLeverAgent(agent: Agent): boolean {
  if (agent.archived) return false;
  if (
    agent.avatar?.kind === "preset" &&
    agent.avatar.value === STARTER_AVATAR_PRESET
  ) {
    return true;
  }
  return false;
}

export function findSecretaryAgent(
  hosts: readonly Pick<AttentionHostSource, "hostId" | "overview" | "isRemote" | "node">[],
): SecretaryAgentMatch | undefined {
  const onlineHosts = hosts.filter(
    (h) => !h.isRemote || !h.node || Boolean(h.node.online),
  );
  const ordered = [
    ...onlineHosts.filter((h) => !h.isRemote),
    ...onlineHosts.filter((h) => h.isRemote),
  ];

  for (const host of ordered) {
    const match = (host.overview?.agents ?? []).find(isStarterLeverAgent);
    if (match) {
      return { hostId: host.hostId, agent: match, isRemote: host.isRemote };
    }
  }
  for (const host of ordered) {
    const match = (host.overview?.agents ?? []).find(
      (a) => !a.archived && a.name.trim().toLowerCase() === "lever",
    );
    if (match) {
      return { hostId: host.hostId, agent: match, isRemote: host.isRemote };
    }
  }
  return undefined;
}

export function selectAttentionItems(params: {
  hosts?: readonly AttentionHostSource[];
  overview?: WorkbenchOverview | Overview;
  localOverview?: WorkbenchOverview | Overview;
  remoteNodes?: readonly RemoteNodeSnapshot[];
  scriptDecisions?: readonly ScriptDecision[];
  localNodeId?: string;
  activeRemoteNode?: NodeDescriptor;
  fallbackTopicTitle?: string;
  cliSourceFallback?: string;
  includeOfflineCached?: boolean;
}): AttentionItem[] {
  const {
    hosts,
    overview,
    localOverview,
    remoteNodes = [],
    scriptDecisions = [],
    localNodeId,
    activeRemoteNode,
    fallbackTopicTitle = "Topic",
    cliSourceFallback = "CLI",
    includeOfflineCached = false,
  } = params;

  const items: AttentionItem[] = [];
  const seenRequestKeys = new Set<string>();

  function collectFromSource(
    hostId: string,
    source: WorkbenchOverview | Overview | NodeOverview | undefined,
    node: NodeDescriptor | undefined,
    isRemote: boolean,
  ) {
    if (!source?.requests?.length) return;
    const nodeId = node?.nodeId || undefined;
    const agentsById = new Map<string, Agent>();
    for (const a of source.agents ?? []) agentsById.set(a.id, a);
    const chatsById = new Map<string, Chat>();
    for (const c of source.chats ?? []) chatsById.set(c.id, c);
    const convsById = new Map<string, Conversation>();
    for (const conv of source.conversations ?? []) convsById.set(conv.id, conv);
    const runsById = new Map<
      string,
      { agentId?: string; startedAt?: string; createdAt?: string }
    >();
    for (const run of source.runs ?? []) {
      runsById.set(
        run.id,
        run as { agentId?: string; startedAt?: string; createdAt?: string },
      );
    }

    for (const request of source.requests) {
      if (request.status !== "pending") continue;
      const reqNodeId = request.nodeId || nodeId || localNodeId || hostId;
      const dedupeKey = `${reqNodeId}:${request.id}`;
      if (seenRequestKeys.has(dedupeKey)) continue;
      seenRequestKeys.add(dedupeKey);

      const conv = convsById.get(request.sessionId);
      const chat = chatsById.get(request.chatId);
      const run = runsById.get(request.runId);
      const agentId =
        conv?.agentId || chat?.agentId || run?.agentId || undefined;
      const agent = agentId ? agentsById.get(agentId) : undefined;
      const agentName = agent?.name?.trim() || "Agent";
      const topicTitle = resolveTopicTitle(conv, chat, fallbackTopicTitle);
      const kind: AttentionItemKind =
        request.kind === "question" ? "question" : "approval";
      const title =
        request.title?.trim() ||
        request.questions?.[0]?.text?.trim() ||
        topicTitle;
      const subtitle =
        request.detail?.trim() ||
        request.questions?.[0]?.text?.trim() ||
        topicTitle;
      const createdAtMs =
        parseMs(run?.startedAt) ||
        parseMs(run?.createdAt) ||
        parseMs(conv?.messageAt) ||
        parseMs(conv?.createdAt) ||
        parseMs(chat?.updatedAt);

      const online = node ? Boolean(node.online) : true;
      const canControl = online && canControlNode(node);

      items.push({
        id: `req:${dedupeKey}`,
        hostId,
        domain: "agent",
        kind,
        title,
        subtitle,
        sourceLabel: `${agentName} · ${topicTitle}`,
        agent,
        agentId,
        agentName,
        topicTitle,
        nodeId: isRemote ? node?.nodeId : undefined,
        nodeName: node?.name,
        node,
        isRemote,
        online,
        canControl,
        createdAtMs,
        request,
        scopePath: agent?.profile?.roots?.[0]?.path,
        chatId: request.chatId,
        sessionId: request.sessionId,
        topicId: conv?.kind === "topic" ? conv.id : undefined,
        runId: request.runId,
      });
    }
  }

  function collectScriptDecisions(
    hostId: string,
    decisions: readonly ScriptDecision[] | undefined,
    node: NodeDescriptor | undefined,
    isRemote: boolean,
  ) {
    if (!decisions?.length) return;
    for (const decision of decisions) {
      if (decision.status !== "pending") continue;
      const sourceLabel = decision.source?.trim() || cliSourceFallback;
      items.push({
        id: isRemote
          ? `script:${hostId}:${decision.id}`
          : `script:${decision.id}`,
        hostId,
        domain: "agent",
        kind: "script",
        title: decision.title?.trim() || sourceLabel,
        subtitle: decision.body?.trim() || sourceLabel,
        sourceLabel,
        agentName: sourceLabel,
        topicTitle: decision.ref?.trim() || cliSourceFallback,
        nodeId: isRemote ? node?.nodeId : undefined,
        nodeName: node?.name,
        node,
        isRemote,
        online: node ? Boolean(node.online) : true,
        canControl: (node ? Boolean(node.online) : true) && canControlNode(node),
        createdAtMs: parseMs(decision.createdAt),
        scriptDecision: decision,
      });
    }
  }

  if (hosts) {
    for (const host of hosts) {
      if (!includeOfflineCached && host.isRemote && host.node && !host.node.online) {
        continue;
      }
      collectFromSource(host.hostId, host.overview, host.node, host.isRemote);
      collectScriptDecisions(
        host.hostId,
        host.scriptDecisions,
        host.node,
        host.isRemote,
      );
    }
  } else {
    const primaryIsRemote = Boolean(
      activeRemoteNode && activeRemoteNode.nodeId !== localNodeId,
    );
    const primaryHostId =
      primaryIsRemote && activeRemoteNode ? activeRemoteNode.nodeId : "local";
    collectFromSource(
      primaryHostId,
      overview,
      activeRemoteNode,
      primaryIsRemote,
    );

    if (activeRemoteNode && localOverview && localOverview !== overview) {
      collectFromSource("local", localOverview, undefined, false);
    }

    for (const entry of remoteNodes) {
      if (!entry.node?.nodeId) continue;
      if (entry.node.nodeId === localNodeId) continue;
      if (!entry.node.online) continue;
      collectFromSource(entry.node.nodeId, entry, entry.node, true);
    }

    collectScriptDecisions(
      primaryHostId,
      scriptDecisions,
      activeRemoteNode,
      primaryIsRemote,
    );
  }

  items.sort((a, b) => {
    const aTime = a.createdAtMs || Number.MAX_SAFE_INTEGER;
    const bTime = b.createdAtMs || Number.MAX_SAFE_INTEGER;
    if (aTime !== bTime) return aTime - bTime;
    return a.id.localeCompare(b.id);
  });

  return items;
}

function resolveAutomationRunAgent(
  run: AutomationRun,
  plan: Automation | undefined,
  agentsById: ReadonlyMap<string, Agent>,
  chatsById: ReadonlyMap<string, Chat>,
): Agent | undefined {
  const explicit = run.agentId || run.execution?.agentId;
  if (explicit && agentsById.has(explicit)) return agentsById.get(explicit);
  if (plan) {
    if (run.targetId) {
      const target = plan.targets?.find((t) => t.id === run.targetId);
      if (target?.agentId && agentsById.has(target.agentId)) {
        return agentsById.get(target.agentId);
      }
    }
    const chat = chatsById.get(plan.destination.chatId || plan.boundChatId || "");
    const fallback = plan.destination.agentId || chat?.agentId;
    if (fallback && agentsById.has(fallback)) return agentsById.get(fallback);
  }
  return undefined;
}

function resolveIssuePendingReason(
  issue: Issue,
  nowMs: number,
): WorkPendingReason | undefined {
  if (issue.done || issue.archived || issue.status === "done" || issue.status === "cancelled") {
    return undefined;
  }
  if (issue.snoozedUntil && issue.snoozedUntil > nowMs) {
    return undefined;
  }
  if (issue.boardStatus === "attention") return "attention";
  if (issue.dueAt && issue.dueAt <= nowMs + DEADLINE_SOON_MS) return "deadline";
  if (issue.snoozedUntil && issue.snoozedUntil <= nowMs) return "snoozed_ended";
  if (issue.boardStatus === "review" || issue.status === "in_review") return "review";
  if (issue.boardStatus === "triage" || issue.status === "triage") return "triage";
  return undefined;
}

function isRunStatusActive(status?: string): boolean {
  return (
    status === "queued" ||
    status === "starting" ||
    status === "running" ||
    status === "cancelling"
  );
}

function skipsRoutineReview(
  state: AutomationRun["notificationState"],
  plan: Automation | undefined,
  status: string | undefined,
  explicitNotify?: boolean,
): boolean {
  if (status !== "completed") return false;
  if (state === "quiet" || state === "handled") return true;
  // "active" also describes ordinary completions. Only an explicit alert
  // overrides silent delivery for a routine report.
  return !explicitNotify && !!plan && notifyPolicyOf(plan) === "silent";
}

interface TopicProgressState {
  conv?: Conversation;
  isActive: boolean;
  isCleared: boolean;
  isRead: boolean;
  isExplicitlyRead: boolean;
}

function inspectTopicProgress(
  sessionId: string | undefined,
  convsById: ReadonlyMap<string, Conversation>,
  activeSessionIds: ReadonlySet<string>,
  readCursors?: Readonly<Record<string, number>>,
  clearedCursors?: Readonly<Record<string, number>>,
  pinnedSessionIds?: ReadonlySet<string>,
  execution?: { sessionRead?: boolean; sessionCleared?: boolean },
): TopicProgressState {
  const conv = sessionId ? convsById.get(sessionId) : undefined;
  const isActive = Boolean(sessionId && activeSessionIds.has(sessionId));
  const serverSessionRead = Boolean(execution?.sessionRead);
  const serverSessionCleared = Boolean(execution?.sessionCleared);
  if (!conv || !sessionId) {
    return {
      conv,
      isActive,
      isCleared: serverSessionCleared,
      isRead: serverSessionRead,
      isExplicitlyRead: serverSessionRead,
    };
  }
  const isPinned =
    (conv.pinnedAt ?? 0) > 0 || Boolean(pinnedSessionIds?.has(sessionId));
  const serverCleared = conv.clearedSequence ?? 0;
  const hasLocalCleared = Boolean(
    clearedCursors &&
      Object.prototype.hasOwnProperty.call(clearedCursors, sessionId),
  );
  const localCleared = hasLocalCleared ? clearedCursors![sessionId] : -1;
  const effectiveCleared = Math.max(
    serverCleared > 0 ? serverCleared : -1,
    localCleared,
  );
  const isCleared =
    !isPinned &&
    ((effectiveCleared >= 0 && conv.unreadSequence <= effectiveCleared) ||
      (!hasLocalCleared && serverSessionCleared));
  const effectiveRead = Math.max(
    conv.readSequence ?? 0,
    readCursors?.[sessionId] ?? 0,
  );
  const isExplicitlyRead =
    (effectiveRead > 0 && effectiveRead >= conv.unreadSequence) ||
    (conv.unreadSequence === 0 && serverSessionRead);
  const isRead =
    conv.unreadSequence === 0 ||
    effectiveRead >= conv.unreadSequence ||
    serverSessionRead;
  return {
    conv,
    isActive,
    isCleared,
    isRead,
    isExplicitlyRead,
  };
}

export function selectUnifiedAttentionItems(params: {
  hosts: readonly AttentionHostSource[];
  fallbackTopicTitle?: string;
  cliSourceFallback?: string;
  automationFallbackLabel?: string;
  worksFallbackLabel?: string;
  nowMs?: number;
  locallySnoozedUntil?: Readonly<Record<string, number>>;
  recoveryAutoConverge?: boolean;
}): UnifiedPendingResult {
  const {
    hosts,
    fallbackTopicTitle = "Topic",
    cliSourceFallback = "CLI",
    automationFallbackLabel = "Automation",
    worksFallbackLabel = "Works",
    nowMs = Date.now(),
    locallySnoozedUntil = {},
    recoveryAutoConverge = true,
  } = params;

  const agentItems = selectAttentionItems({
    hosts,
    fallbackTopicTitle,
    cliSourceFallback,
    includeOfflineCached: true,
  });

  const pendingRequestRunKeys = new Set<string>();
  for (const item of agentItems) {
    if (item.runId) pendingRequestRunKeys.add(`${item.hostId}:${item.runId}`);
  }

  const automationItems: AttentionItem[] = [];
  const readReports: AttentionItem[] = [];
  const worksItems: AttentionItem[] = [];
  const snoozed: AttentionItem[] = [];
  const offlineHosts: OfflineHostAttentionInfo[] = [];
  const coveredIssueKeys = new Set<string>();
  const activeSessionKeys = new Set<string>();

  for (const host of hosts) {
    const online = host.node ? Boolean(host.node.online) : true;
    const canControl = online && canControlNode(host.node);

    const agentsById = new Map<string, Agent>();
    for (const a of host.overview?.agents ?? []) agentsById.set(a.id, a);
    const chatsById = new Map<string, Chat>();
    for (const c of host.overview?.chats ?? []) chatsById.set(c.id, c);
    const convsById = new Map<string, Conversation>();
    for (const conv of host.overview?.conversations ?? []) {
      convsById.set(conv.id, conv);
    }
    const activeSessionIds = new Set<string>();
    if (online) {
      for (const r of host.overview?.runs ?? []) {
        if (isRunStatusActive(r.status) && r.sessionId) {
          activeSessionIds.add(r.sessionId);
          activeSessionKeys.add(`${host.hostId}:${r.sessionId}`);
        }
      }
    }
    const plansById = new Map<string, Automation>();
    for (const p of host.automations ?? []) plansById.set(p.id, p);
    const issuesById = new Map<string, Issue>();
    for (const issue of host.issues ?? []) issuesById.set(issue.id, issue);

    // 0. Collect open PR/MR Watch alerts (GitHub PR / GitLab MR CI failures, review comments, conflicts)
    for (const alert of host.prAlerts ?? []) {
      if (alert.status !== "open") continue;
      const agent = agentsById.get(alert.agentId);
      const conv = convsById.get(alert.sessionId);
      const chat = chatsById.get(alert.chatId);
      const topicTitle =
        conv?.title?.trim() ||
        chat?.title?.trim() ||
        `${alert.repo}#${alert.prNumber}`;
      const evidence: AttentionEvidence[] = [];
      if (alert.logExcerpt?.trim()) {
        evidence.push({
          source: alert.kind === "review_comments" ? "Review" : "CI",
          text: alert.logExcerpt.trim(),
        });
      }
      const forgeSourceLabel = formatForgeSourceLabel(
        alert.provider,
        alert.providerKind,
        alert.providerName,
      );
      agentItems.push({
        id: `${host.hostId}:pr:${alert.id}`,
        hostId: host.hostId,
        domain: "agent",
        kind: "pr_watch",
        title: alert.title,
        subtitle: alert.summary || `${alert.repo} · ${alert.headSha?.slice(0, 7) ?? ""}`,
        sourceLabel: forgeSourceLabel,
        agent,
        agentId: alert.agentId || undefined,
        agentName: agent?.name || forgeSourceLabel,
        topicTitle,
        nodeId: host.isRemote ? host.node?.nodeId : undefined,
        nodeName: host.node?.name,
        node: host.node,
        isRemote: host.isRemote,
        online,
        canControl,
        createdAtMs: parseMs(alert.updatedAt) || parseMs(alert.createdAt),
        prAlert: alert,
        evidence: evidence.length ? evidence : undefined,
        chatId: alert.chatId || undefined,
        sessionId: alert.sessionId || undefined,
        topicId: conv?.kind === "topic" ? conv.id : undefined,
      });
    }

    // 1. Collect Automation pending items (synced to each Topic's latest round)
    const seenAutoPlan = new Set<string>();
    const sortedRuns = [...(host.automationRuns ?? [])].sort(
      (a, b) =>
        (parseMs(b.latestActivityAt) || parseMs(b.createdAt)) -
        (parseMs(a.latestActivityAt) || parseMs(a.createdAt)),
    );
    for (const run of sortedRuns) {
      if (run.done || run.execution?.done) continue;
      const pendingRunId = run.pendingNotificationRunId;
      const hasFollowUp =
        (run.replyCount ?? 0) > 0 ||
        Boolean(
          run.latestRunId &&
            run.execution?.runId &&
            run.latestRunId !== run.execution.runId,
        );
      const effectiveStatus =
        hasFollowUp && run.latestStatus ? run.latestStatus : run.status;
      const effectiveRunId =
        hasFollowUp && run.latestRunId
          ? run.latestRunId
          : run.execution?.runId;
      const effectiveError = hasFollowUp
        ? (run.latestError ?? "")
        : (run.error ?? "");
      const showingFollowUp =
        hasFollowUp && (!pendingRunId || pendingRunId === run.latestRunId);
      const effectiveSummary =
        showingFollowUp && run.latestSummary ? run.latestSummary : run.summary;
      const effectiveFinishedAt =
        hasFollowUp && run.latestFinishedAt
          ? run.latestFinishedAt
          : run.finishedAt;

      const topicState = inspectTopicProgress(
        run.execution?.sessionId,
        convsById,
        activeSessionIds,
        host.readCursors,
        host.clearedCursors,
        host.pinnedSessionIds,
        run.execution,
      );

      if (
        effectiveStatus === "skipped" ||
        ((isRunStatusActive(effectiveStatus) || topicState.isActive) &&
          (!pendingRunId || isRunStatusActive(run.status)))
      ) {
        continue;
      }
      if (
        (effectiveRunId &&
          pendingRequestRunKeys.has(`${host.hostId}:${effectiveRunId}`)) ||
        (run.execution?.runId &&
          pendingRequestRunKeys.has(`${host.hostId}:${run.execution.runId}`))
      ) {
        continue;
      }

      const plan = plansById.get(run.automationId);
      const isFailed = effectiveStatus === "failed";
      const hasLinkedUnaccepted = (run.workItemIds ?? []).some((id) => {
        const linked = issuesById.get(id);
        return (
          !linked || (!linked.done && !linked.archived && linked.status === "triage")
        );
      });

      const coverAutomationReview = () => {
        const review = issuesById.get(run.id);
        if (
          review?.sourceKind === "automation" &&
          resolveIssuePendingReason(review, nowMs) === "review"
        ) {
          coveredIssueKeys.add(`${host.hostId}:${run.id}`);
        }
      };

      const reportState = run.execution?.reportState;
      // An exact receipt wins over a session-wide read flag, in either direction.
      // Older hosts lack result cursors and retain their existing fallback.
      const read = reportState
        ? reportState === "read"
        : hasFollowUp ? topicState.isRead : topicState.isExplicitlyRead;
      const recoveredFromFailure =
        run.status === "failed" &&
        hasFollowUp &&
        effectiveStatus === "completed" &&
        !effectiveError;
      const plainReport = effectiveStatus === "completed" &&
        !pendingRunId && !effectiveError && !hasLinkedUnaccepted &&
        (!recoveredFromFailure || recoveryAutoConverge);
      const id = `auto:${host.hostId}:${run.id}`;
      const effectiveSnooze = Math.max(
        run.snoozedUntil ?? 0, locallySnoozedUntil[id] ?? 0,
      ) || undefined;
      const readReport = plainReport && read && !effectiveSnooze;
      // Only read-bound plain reports converge on sidebar clear; unresolved
      // failures (recovery), decisions, and linked board items stay protected.
      if (topicState.isCleared && !hasLinkedUnaccepted && !pendingRunId &&
          !isFailed && !effectiveError &&
          effectiveStatus !== "waiting_user" && !effectiveSnooze &&
          reportState !== "kept" && (!recoveredFromFailure || recoveryAutoConverge)) {
        coverAutomationReview();
        continue;
      }
      if (readReport) coverAutomationReview();

      const notificationState = hasFollowUp
        ? run.latestNotificationState
        : run.notificationState;
      const skipReview = skipsRoutineReview(
        notificationState,
        // A follow-up is a new turn, not another silent scheduled outcome.
        hasFollowUp ? undefined : plan,
        effectiveStatus,
        run.execution?.explicitNotify,
      );
      const hasFollowUpResult =
        hasFollowUp &&
        effectiveStatus === "completed" &&
        !skipReview;
      const hasRichDeliverable =
        !skipReview &&
        effectiveStatus === "completed" &&
        Boolean(
          run.reportItems?.length ||
            run.pullRequests?.length ||
            run.changeSummary?.files,
        );
      const needsAttention =
        Boolean(pendingRunId) ||
        isFailed ||
        Boolean(effectiveError) ||
        effectiveStatus === "waiting_user" ||
        hasLinkedUnaccepted ||
        hasRichDeliverable ||
        hasFollowUpResult;

      if (!needsAttention) {
        if (skipReview) coverAutomationReview();
        continue;
      }

      // Coalesce reports, never distinct decisions from different fires.
      const planKey = `${host.hostId}:${run.automationId}:${run.targetId || ""}`;
      if (!readReport && plainReport && reportState !== "kept" && !effectiveSnooze) {
        if (seenAutoPlan.has(planKey)) {
          coverAutomationReview();
          continue;
        }
        seenAutoPlan.add(planKey);
      }

      // A board-backed automation fire also exists as its own routine review
      // issue. Never show both cards for the same fire, while keeping
      // independent deadlines and manual proposals visible.
      coverAutomationReview();

      const linkedIssues: Issue[] = [];
      for (const wid of run.workItemIds ?? []) {
        const found = issuesById.get(wid);
        if (found && !found.archived && !found.done && found.status === "triage") {
          coveredIssueKeys.add(`${host.hostId}:${wid}`);
          linkedIssues.push(found);
        }
      }

      const agent = resolveAutomationRunAgent(run, plan, agentsById, chatsById);
      const agentName = agent?.name?.trim() || automationFallbackLabel;
      const planName =
        plan?.name?.trim() || run.name?.trim() || automationFallbackLabel;
      const startedMs = parseMs(run.createdAt);
      const finishedMs = parseMs(effectiveFinishedAt);
      const durationMs =
        startedMs > 0 && finishedMs >= startedMs
          ? finishedMs - startedMs
          : undefined;

      const evidence: AttentionEvidence[] = [];
      if (effectiveError) {
        evidence.push({ source: "Error", text: effectiveError });
      }
      for (const item of run.reportItems ?? []) {
        evidence.push({ source: planName, text: item });
      }
      for (const pr of run.pullRequests ?? []) {
        evidence.push({
          source: `PR #${pr.number}`,
          text: pr.label || pr.repository,
        });
      }

      const item: AttentionItem = {
        id,
        hostId: host.hostId,
        domain: "automation",
        kind: "automation_run",
        title:
          effectiveSummary?.trim() ||
          run.reportItems?.[0]?.trim() ||
          (isFailed ? `${planName} · ${effectiveError || "Failed"}` : planName),
        subtitle:
          effectiveError?.trim() ||
          run.reportItems?.[0]?.trim() ||
          effectiveSummary?.trim() ||
          planName,
        sourceLabel: planName,
        agent,
        agentId: agent?.id,
        agentName,
        topicTitle: run.execution?.title?.trim() || planName,
        nodeId: host.isRemote ? host.node?.nodeId : undefined,
        nodeName: host.node?.name,
        node: host.node,
        isRemote: host.isRemote,
        online,
        canControl,
        createdAtMs:
          parseMs(run.latestActivityAt) ||
          parseMs(effectiveFinishedAt) ||
          parseMs(run.createdAt),
        automationRun: run,
        automationPlan: plan,
        linkedIssues: linkedIssues.length ? linkedIssues : undefined,
        scopePath: run.scopePath || agent?.profile?.roots?.[0]?.path,
        durationMs,
        effectiveStatus,
        followUpCount: run.replyCount || (hasFollowUp ? 1 : undefined),
        topicUpdated: showingFollowUp || (hasFollowUp && Boolean(effectiveError)),
        report: plainReport && effectiveRunId && run.execution?.resultSequence
          ? { id: run.id, runId: effectiveRunId, sequence: run.execution.resultSequence }
          : undefined,
        evidence: evidence.length ? evidence : undefined,
        pullRequests: run.pullRequests,
        changeSummary: run.changeSummary,
        snoozedUntil: effectiveSnooze,
        chatId: run.execution?.chatId,
        sessionId: run.execution?.sessionId,
        topicId: run.execution?.topic ? run.execution.sessionId : undefined,
        runId: pendingRunId || effectiveRunId,
      };

      if (readReport) {
        if (item.report && online) readReports.push(item);
      } else if (effectiveSnooze && effectiveSnooze > nowMs) {
        snoozed.push(item);
      } else {
        automationItems.push(item);
      }
    }

    // 2. Collect Works pending & snoozed issues (synced to execution Topic progress)
    for (const issue of host.issues ?? []) {
      if (
        issue.done ||
        issue.archived ||
        issue.status === "done" ||
        issue.status === "cancelled"
      ) {
        continue;
      }
      if (coveredIssueKeys.has(`${host.hostId}:${issue.id}`)) continue;
      if (
        issue.execution?.runId &&
        pendingRequestRunKeys.has(`${host.hostId}:${issue.execution.runId}`)
      ) {
        continue;
      }

      const execSessionId = issue.execution?.sessionId;
      const topicState = inspectTopicProgress(
        execSessionId,
        convsById,
        activeSessionIds,
        host.readCursors,
        host.clearedCursors,
        host.pinnedSessionIds,
        issue.execution,
      );
      if (topicState.isActive || isRunStatusActive(issue.execution?.status)) {
        continue;
      }

      const agentId =
        issue.assigneeAgentId ||
        issue.execution?.agentId ||
        issue.defaultAgentId ||
        issue.createdByAgentId ||
        undefined;
      const agent = agentId ? agentsById.get(agentId) : undefined;
      const agentName = agent?.name?.trim() || worksFallbackLabel;
      const sourceLabel =
        issue.sourceName?.trim() ||
        issue.externalRef?.trim() ||
        issue.source?.trim() ||
        worksFallbackLabel;

      const evidence: AttentionEvidence[] = [];
      if (issue.localNote?.trim()) {
        evidence.push({ source: "Local note", text: issue.localNote.trim() });
      }
      if (issue.body?.trim() && issue.body.trim() !== issue.summary?.trim()) {
        evidence.push({
          source: sourceLabel,
          text:
            issue.body.trim().length > 260
              ? `${issue.body.trim().slice(0, 260)}…`
              : issue.body.trim(),
        });
      }

      const workFollowUpCount = issue.execution?.replyCount || undefined;
      const baseItem: AttentionItem = {
        id: `work:${host.hostId}:${issue.id}`,
        hostId: host.hostId,
        domain: "works",
        kind: "work_item",
        title: issue.title?.trim() || sourceLabel,
        subtitle:
          issue.summary?.trim() ||
          issue.localNote?.trim() ||
          issue.body?.trim().slice(0, 180) ||
          sourceLabel,
        sourceLabel,
        agent,
        agentId: agent?.id,
        agentName,
        topicTitle:
          issue.execution?.title?.trim() ||
          issue.title?.trim() ||
          fallbackTopicTitle,
        nodeId: host.isRemote ? host.node?.nodeId : undefined,
        nodeName: host.node?.name,
        node: host.node,
        isRemote: host.isRemote,
        online,
        canControl,
        createdAtMs:
          parseMs(issue.execution?.activityAt) ||
          parseMs(issue.updatedAt) ||
          parseMs(issue.createdAt),
        issue,
        effectiveStatus: issue.execution?.status,
        followUpCount: workFollowUpCount,
        topicUpdated: Boolean(workFollowUpCount && workFollowUpCount > 0),
        snoozedUntil: issue.snoozedUntil,
        evidence: evidence.length ? evidence : undefined,
        chatId: issue.execution?.chatId || issue.origin?.chatId,
        sessionId: issue.execution?.sessionId || issue.origin?.sessionId,
        topicId: issue.execution?.topic
          ? issue.execution.sessionId
          : issue.origin?.topic
            ? issue.origin.sessionId
            : undefined,
        runId: issue.execution?.runId || issue.origin?.runId,
      };

      if (issue.snoozedUntil && issue.snoozedUntil > nowMs) {
        snoozed.push(baseItem);
        continue;
      }

      const reason = resolveIssuePendingReason(issue, nowMs);
      if (!reason) continue;
      if (
        reason === "review" &&
        issue.sourceKind === "automation" &&
        (issue.execution?.reportState === "read" || skipsRoutineReview(
          issue.execution?.notificationState,
          workFollowUpCount ? undefined : plansById.get(issue.automationId || ""),
          issue.execution?.status,
          issue.execution?.explicitNotify,
        ))
      ) {
        // The automation's own execution record is an audit surface, not a
        // proposal awaiting review. Explicit manual work items are separate
        // issues and deliberately do not take this branch.
        continue;
      }

      // Board work items are bound to board state and completely decoupled from
      // sidebar session clearing: clearing an origin chat must never hide an
      // open review or attention task. Only a clean completed follow-up on an
      // execution-driven task auto-converges when recoveryAutoConverge is on.
      if (reason === "review" || reason === "attention") {
        if (
          recoveryAutoConverge &&
          workFollowUpCount &&
          workFollowUpCount > 0 &&
          issue.execution?.status === "completed"
        ) {
          continue;
        }
      }

      worksItems.push({ ...baseItem, workReason: reason });
    }
  }

  // Order: urgent running blocks first (oldest first), then automation items (newest first), then works (deadline/triage)
  automationItems.sort((a, b) => b.createdAtMs - a.createdAtMs);
  const workRank: Record<WorkPendingReason, number> = {
    attention: 0,
    deadline: 1,
    snoozed_ended: 2,
    review: 3,
    triage: 4,
  };
  worksItems.sort((a, b) => {
    const ra = a.workReason ? workRank[a.workReason] : 9;
    const rb = b.workReason ? workRank[b.workReason] : 9;
    if (ra !== rb) return ra - rb;
    return b.createdAtMs - a.createdAtMs;
  });
  snoozed.sort((a, b) => (a.snoozedUntil ?? 0) - (b.snoozedUntil ?? 0));

  const pending = [...agentItems, ...automationItems, ...worksItems];
  const cachedByHost = new Map<string, number>();
  for (const item of pending) {
    if (!item.online) {
      cachedByHost.set(item.hostId, (cachedByHost.get(item.hostId) ?? 0) + 1);
    }
  }
  for (const host of hosts) {
    if (host.isRemote && host.node && !host.node.online) {
      offlineHosts.push({
        hostId: host.hostId,
        name: host.node.name || host.hostId,
        platform: host.node.platform,
        lastSyncedAt: host.nodeDiagnostics?.lastSyncedAt,
        lastSeenAt: host.nodeDiagnostics?.lastSeenAt,
        accessMode: host.nodeDiagnostics?.accessMode,
        route: host.route,
        lastRoute: host.nodeDiagnostics?.lastRoute,
        reconnecting: host.reconnecting,
        canWakeSsh: host.nodeDiagnostics?.canWakeSsh,
        disconnectStage: host.nodeDiagnostics?.disconnectStage,
        disconnectReason: host.nodeDiagnostics?.disconnectReason,
        cachedPendingCount: cachedByHost.get(host.hostId) ?? 0,
      });
    }
  }

  return {
    pending,
    readReports,
    snoozed,
    offlineHosts,
    domainCounts: {
      agent: agentItems.length,
      automation: automationItems.length,
      works: worksItems.length,
      total: pending.length,
    },
    activeSessionKeys,
  };
}

export function formatWaitDuration(
  createdAtMs: number,
  nowMs: number,
  zh: boolean,
): string {
  if (!createdAtMs || createdAtMs <= 0) return "";
  const diffSec = Math.max(0, Math.floor((nowMs - createdAtMs) / 1000));
  if (diffSec < 60) return zh ? "刚刚" : "Just now";
  const mins = Math.floor(diffSec / 60);
  if (mins < 60) return zh ? `${mins} 分钟前` : `${mins}m ago`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return zh ? `${hours} 小时前` : `${hours}h ago`;
  const days = Math.floor(hours / 24);
  return zh ? `${days} 天前` : `${days}d ago`;
}

export function buildCardQuoteForSecretary(
  item: AttentionItem,
  zh: boolean,
  liveText?: string,
): MessageQuote {
  const domainLabel =
    item.domain === "agent"
      ? zh
        ? "运行阻塞"
        : "Running blocker"
      : item.domain === "automation"
        ? zh
          ? "自动化"
          : "Automation"
        : zh
          ? "工作"
          : "Works";
  const lines: string[] = [
    `[${domainLabel}] ${item.title}`,
  ];
  if (item.sourceLabel && item.sourceLabel !== item.title) {
    lines.push(zh ? `来源：${item.sourceLabel}` : `Source: ${item.sourceLabel}`);
  }
  if (item.request?.detail) {
    lines.push(item.request.detail.trim());
  } else if (item.automationRun?.error) {
    lines.push(zh ? `异常：${item.automationRun.error}` : `Error: ${item.automationRun.error}`);
  }
  const trimmedLive = liveText?.trim();
  if (trimmedLive) {
    lines.push(
      trimmedLive.length > 1600
        ? `${trimmedLive.slice(0, 1600)}…`
        : trimmedLive,
    );
  } else {
    if (
      item.subtitle &&
      item.subtitle !== item.title &&
      item.subtitle !== item.request?.detail
    ) {
      lines.push(item.subtitle);
    }
    if (item.automationRun?.reportItems?.length) {
      for (const entry of item.automationRun.reportItems.slice(0, 4)) {
        lines.push(`• ${entry}`);
      }
    }
    if (item.issue?.body?.trim() && item.issue.body.trim() !== item.subtitle) {
      const trimmed = item.issue.body.trim();
      lines.push(trimmed.length > 320 ? `${trimmed.slice(0, 320)}…` : trimmed);
    }
  }
  if (item.issue?.localNote?.trim()) {
    lines.push(
      zh
        ? `本地备注：${item.issue.localNote.trim()}`
        : `Local note: ${item.issue.localNote.trim()}`,
    );
  }
  return {
    runId: item.runId || item.id,
    role: "assistant",
    author: item.sourceLabel
      ? `${item.agentName} · ${item.sourceLabel}`
      : item.agentName,
    text: lines.join("\n"),
  };
}
