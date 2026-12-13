import type {
  Agent,
  Chat,
  Conversation,
  Overview,
  Request,
  ScriptDecision,
} from "../../api/types.gen.ts";
import type { NodeDescriptor } from "../../api/hub.gen.ts";
import type { NodeOverview } from "../nodes/nodes.ts";
import type { WorkbenchOverview } from "../../components/workbench/workbenchOverview.ts";

export type AttentionItemKind = "approval" | "question" | "script";

export interface AttentionItem {
  id: string;
  hostId: string;
  kind: AttentionItemKind;
  title: string;
  subtitle: string;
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
  chatId?: string;
  sessionId?: string;
  topicId?: string;
  runId?: string;
}

export interface ResolvedAttentionEntry {
  id: string;
  hostId?: string;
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
  resolvedAtMs: number;
  chatId?: string;
  topicId?: string;
}

export interface AttentionHostSource {
  hostId: string;
  overview?: WorkbenchOverview | Overview;
  node?: NodeDescriptor;
  isRemote: boolean;
  scriptDecisions?: readonly ScriptDecision[];
}

export type RemoteNodeSnapshot = NodeOverview & {
  route?: string;
  rttMs?: number;
};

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
    const runsById = new Map<string, { agentId?: string; startedAt?: string; createdAt?: string }>();
    for (const run of source.runs ?? []) {
      runsById.set(run.id, run as { agentId?: string; startedAt?: string; createdAt?: string });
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
      const agentId = conv?.agentId || chat?.agentId || run?.agentId || undefined;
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
      const canControl = canControlNode(node);

      items.push({
        id: `req:${dedupeKey}`,
        hostId,
        kind,
        title,
        subtitle,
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
        id: isRemote ? `script:${hostId}:${decision.id}` : `script:${decision.id}`,
        hostId,
        kind: "script",
        title: decision.title?.trim() || sourceLabel,
        subtitle: decision.body?.trim() || sourceLabel,
        agentName: sourceLabel,
        topicTitle: decision.ref?.trim() || cliSourceFallback,
        nodeId: isRemote ? node?.nodeId : undefined,
        nodeName: node?.name,
        node,
        isRemote,
        online: node ? Boolean(node.online) : true,
        canControl: canControlNode(node),
        createdAtMs: parseMs(decision.createdAt),
        scriptDecision: decision,
      });
    }
  }

  if (hosts) {
    for (const host of hosts) {
      if (host.isRemote && host.node && !host.node.online) continue;
      collectFromSource(host.hostId, host.overview, host.node, host.isRemote);
      collectScriptDecisions(
        host.hostId,
        host.scriptDecisions,
        host.node,
        host.isRemote,
      );
    }
  } else {
    // 1. Primary active workbench overview (local desktop, or currently active remote/hub node)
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

    // 2. When desktop is currently viewing a remote peer, also include the local machine's pending requests
    if (activeRemoteNode && localOverview && localOverview !== overview) {
      collectFromSource("local", localOverview, undefined, false);
    }

    // 3. All other connected remote peer nodes (from /api/nodes -> effectiveNodes)
    for (const entry of remoteNodes) {
      if (!entry.node?.nodeId) continue;
      if (entry.node.nodeId === localNodeId) continue;
      if (!entry.node.online) continue;
      collectFromSource(entry.node.nodeId, entry, entry.node, true);
    }

    // 4. External CLI / script decision cards (lever decision)
    collectScriptDecisions(
      primaryHostId,
      scriptDecisions,
      activeRemoteNode,
      primaryIsRemote,
    );
  }

  // Sort oldest-first so longest-waiting blocked tasks stay at the top
  items.sort((a, b) => {
    const aTime = a.createdAtMs || Number.MAX_SAFE_INTEGER;
    const bTime = b.createdAtMs || Number.MAX_SAFE_INTEGER;
    if (aTime !== bTime) return aTime - bTime;
    return a.id.localeCompare(b.id);
  });

  return items;
}

export function formatWaitDuration(createdAtMs: number, nowMs: number, zh: boolean): string {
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
