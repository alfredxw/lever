import type { InfiniteData, QueryClient } from "@tanstack/react-query";
import type {
  ComposerMeta,
  NodeDescriptor,
  NodeOverview as PeerNodeOverview,
  PeerComparison,
  PermissionOption,
  ProviderCatalog,
  Receipt,
} from "./hub.gen.ts";
import type {
  Agent,
  Catalog,
  ChatView,
  AgentTopicsView,
  FileSearch,
  MessageQuote,
  ModelInfo,
  Overview,
  PermissionInfo,
  Project,
  ProviderCapabilities,
  ProviderInfo,
  Reference,
  Request,
  Run,
  Session,
  SessionRuns,
  SessionView,
  TopicSource,
} from "./types.gen.ts";
import {
  mergeRunSnapshot,
  patchCachedOverview,
  resetProgressRevisions,
  syncOverviewRunItems,
} from "./runProgress.ts";
import {
  ACTIVE_STATUSES,
  isOptimisticRunId,
  optimisticRunId,
  rememberRunSendKey,
} from "./sendCache.ts";

export type PeerNodeConfig = {
  nodeId: string;
  node: NodeDescriptor;
  spaceId: string;
};

export type RawApiCaller = <T>(
  path: string,
  body?: unknown,
  method?: string,
  signal?: AbortSignal,
) => Promise<T>;

type PeerSessionRunsResponse = SessionRuns & {
  session?: Session;
  queuedRuns?: Run[];
};

const COMPOSER_META_TTL_MS = 60_000;
const MAX_COMPOSER_META_ENTRIES = 64;
const MAX_CACHED_RUNS = 500;
const TRIM_CACHED_RUNS = 350;
const MAX_CACHED_SESSIONS = 400;
const TRIM_CACHED_SESSIONS = 280;

// Keep delayed responses and identically named sessions isolated by device.
class PeerCache {
  readonly nodeId: string;
  constructor(nodeId: string) {
    this.nodeId = nodeId;
  }
  composerMetaCache = new Map<string, { data: ComposerMeta; at: number }>();
  composerMetaInflight = new Map<string, Promise<ComposerMeta | null>>();
  inflightSessionRuns = new Map<string, Promise<PeerSessionRunsResponse>>();
  knownAgentIds: string[] = [];
  knownChatAgents = new Map<string, string>();
  cachedRuns = new Map<string, Run>();
  cachedSessions = new Map<string, Session>();
}

const peerCaches = new WeakMap<QueryClient, PeerCache>();
function cacheFor(client: QueryClient, nodeId: string) {
  let cache = peerCaches.get(client);
  if (!cache || cache.nodeId !== nodeId) {
    cache = new PeerCache(nodeId);
    peerCaches.set(client, cache);
  }
  return cache;
}

export function clearPeerCache(client: QueryClient) {
  peerCaches.delete(client);
}

export function invalidatePeerSessionCache(
  client: QueryClient,
  sessionId?: string,
) {
  const cache = peerCaches.get(client);
  if (!cache) return;
  if (sessionId) {
    cache.cachedSessions.delete(sessionId);
    cache.inflightSessionRuns.delete(sessionId);
  } else {
    cache.cachedSessions.clear();
    cache.inflightSessionRuns.clear();
  }
}

export function invalidatePeerComposerCache(client: QueryClient) {
  const cache = peerCaches.get(client);
  if (!cache) return;
  cache.composerMetaCache.clear();
  cache.composerMetaInflight.clear();
}

export function hasDirectoryOverview(entry: PeerNodeOverview): boolean {
  return Boolean(
    entry.agents?.length ||
      entry.syncCursor?.epoch ||
      (entry.cursor ?? 0) > 0,
  );
}

export function shouldApplyDirectoryOverview(
  previous: Overview | undefined,
  entry: PeerNodeOverview,
  state?: { isInvalidated?: boolean; fetchStatus?: string },
): boolean {
  if (!previous) return true;
  const prevEpoch = previous.syncCursor?.epoch;
  const nextEpoch = entry.syncCursor?.epoch;
  if (prevEpoch && nextEpoch && prevEpoch !== nextEpoch) return true;
  const nextCursor = entry.cursor ?? 0;
  const prevCursor = previous.cursor ?? 0;
  if (nextCursor <= prevCursor) return false;
  return !(state?.isInvalidated && state.fetchStatus === "fetching");
}

export function peerApiBaseUrl(peer: PeerNodeConfig | null): string {
  return peer ? `/api/nodes/${encodeURIComponent(peer.nodeId)}` : "/api";
}

export function peerApiUrl(peer: PeerNodeConfig | null, path: string): string {
  if (!peer || path.startsWith("/nodes/") || path.startsWith("/spaces/")) {
    return `/api${path}`;
  }
  return `${peerApiBaseUrl(peer)}${path}`;
}

export function workspaceWatchSpec(
  agentId: string,
  sessionId?: string,
  workingCopyId?: string,
): string {
  const id = agentId.trim();
  if (!id) return "";
  const sid = sessionId?.trim();
  if (sid) return `${id}:s:${sid}`;
  const wid = workingCopyId?.trim();
  if (wid) return `${id}:w:${wid}`;
  return id;
}

export interface PeerRealtimeConfig {
  wsPath: string;
  overviewChannel: string;
  worksChannel: string;
  chatChannel: (chatId: string) => string;
  liveChannel: (chatId: string) => string;
  workspaceChannel: (spec: string) => string;
}

export function peerRealtimeConfig(
  peer: PeerNodeConfig | null = null,
): PeerRealtimeConfig {
  if (!peer) {
    return {
      wsPath: "/api/realtime",
      overviewChannel: "local:overview",
      worksChannel: "local:works",
      chatChannel: (chatId) => `local:chat:${chatId}`,
      liveChannel: (chatId) => `local:live:${chatId}`,
      workspaceChannel: (spec) => `local:ws:${spec}`,
    };
  }
  const nodeId = peer.nodeId;
  return {
    wsPath: peer.spaceId
      ? `/api/spaces/${encodeURIComponent(peer.spaceId)}/realtime`
      : "/api/realtime",
    overviewChannel: `node:${nodeId}:overview`,
    worksChannel: `node:${nodeId}:works`,
    chatChannel: (chatId) => `node:${nodeId}:chat:${chatId}`,
    liveChannel: (chatId) => `node:${nodeId}:live:${chatId}`,
    workspaceChannel: (spec) => `node:${nodeId}:ws:${spec}`,
  };
}

function nodeSubPath(nodeId: string, path: string): string {
  return `/nodes/${encodeURIComponent(nodeId)}${path}`;
}

function ensureCommandId(body: unknown): unknown {
  if (body instanceof FormData) return body;
  const record =
    body && typeof body === "object" && !Array.isArray(body)
      ? (body as Record<string, unknown>)
      : {};
  if (typeof record.commandId === "string" && record.commandId) return record;
  return { ...record, commandId: crypto.randomUUID() };
}

function normalizeRun(run: Run, fallback?: Run): Run {
  // Peer overviews omit the transcript. Reuse it before comparing snapshots
  // so its length cannot make stale controls win over fresh run metadata.
  const items = Array.isArray(run.items) ? run.items : (fallback?.items ?? []);
  const attachments = Array.isArray(run.attachments) ? run.attachments : [];
  const normalized =
    items === run.items && attachments === run.attachments
      ? run
      : { ...run, items, attachments };
  return fallback ? mergeRunSnapshot(normalized, fallback) : normalized;
}

function normalizeRequest(req: Request): Request {
  const questions = Array.isArray(req.questions) ? req.questions : [];
  return questions === req.questions ? req : { ...req, questions };
}

function normalizeSession(session: Session): Session {
  const roots = Array.isArray(session.roots) ? session.roots : [];
  return roots === session.roots ? session : { ...session, roots };
}

function normalizeAgent(agent: Agent): Agent {
  const roots = Array.isArray(agent.profile?.roots) ? agent.profile.roots : [];
  if (roots === agent.profile?.roots) return agent;
  return { ...agent, profile: { ...agent.profile, roots } };
}

function syncPeerPage(
  queryClient: QueryClient,
  cache: PeerCache,
  page: SessionRuns & { session?: Session; sessions?: Session[] },
  scope?: { chatId?: string; sessionId?: string },
) {
  // The page still belongs to its history query. It may only update shared
  // state if it hasn't been overtaken by a newer event or a host restore.
  if (peerCaches.get(queryClient) !== cache) return;
  const old = queryClient.getQueryData<Overview>(["overview"]);
  if (
    old &&
    ((page.syncCursor?.epoch &&
      old.syncCursor?.epoch &&
      page.syncCursor.epoch !== old.syncCursor.epoch) ||
      page.cursor < old.cursor)
  ) {
    return;
  }
  rememberRunsAndSessions(cache, page.runs, page.sessions, page.session);
  syncOverviewRunItems(queryClient, page.runs);
  mergeOverviewRequests(queryClient, page.requests, scope);
}

function mergeOverviewRequests(
  queryClient: QueryClient,
  list: Request[] = [],
  scope?: { chatId?: string; sessionId?: string },
) {
  if (!list.length && !scope?.chatId && !scope?.sessionId) return;
  patchCachedOverview(queryClient, (old) => {
    const byId = new Map(old.requests.map((item) => [item.id, item]));
    const pendingInScope = new Set<string>();
    let changed = false;
    for (const rawReq of list) {
      const req = normalizeRequest(rawReq);
      const existing = byId.get(req.id);
      if (req.status === "pending") {
        pendingInScope.add(req.id);
        if (
          !existing ||
          existing.status !== req.status ||
          existing.expiresAt !== req.expiresAt ||
          JSON.stringify(existing.clarifications ?? []) !==
            JSON.stringify(req.clarifications ?? [])
        ) {
          byId.set(req.id, req);
          changed = true;
        }
      } else if (existing) {
        byId.delete(req.id);
        changed = true;
      }
    }
    if (scope?.chatId || scope?.sessionId) {
      for (const [id, item] of byId) {
        if (pendingInScope.has(id)) continue;
        const matchesScope = scope.sessionId
          ? item.sessionId === scope.sessionId
          : item.chatId === scope.chatId;
        if (matchesScope) {
          byId.delete(id);
          changed = true;
        }
      }
    }
    return changed ? { ...old, requests: [...byId.values()] } : old;
  });
}

function rememberRunsAndSessions(
  { cachedRuns, cachedSessions }: PeerCache,
  runs?: Run[],
  sessions?: Session[],
  singleSession?: Session,
) {
  if (runs) {
    for (const run of runs) {
      cachedRuns.set(run.id, run);
    }
  }
  if (sessions) {
    for (const session of sessions) {
      cachedSessions.set(session.id, session);
    }
  }
  if (singleSession) {
    cachedSessions.set(singleSession.id, singleSession);
  }
  if (cachedRuns.size > MAX_CACHED_RUNS) {
    const excess = cachedRuns.size - TRIM_CACHED_RUNS;
    let removed = 0;
    for (const key of cachedRuns.keys()) {
      cachedRuns.delete(key);
      if (++removed >= excess) break;
    }
  }
  if (cachedSessions.size > MAX_CACHED_SESSIONS) {
    const excess = cachedSessions.size - TRIM_CACHED_SESSIONS;
    let removed = 0;
    for (const key of cachedSessions.keys()) {
      cachedSessions.delete(key);
      if (++removed >= excess) break;
    }
  }
}

function mapCapabilities(
  caps?: ProviderCatalog["capabilities"],
): ProviderCapabilities {
  return {
    steering: Boolean(caps?.steering),
    images: Boolean(caps?.images),
    files: Boolean(caps?.files),
    multiRoot: true,
    mcp: Boolean(caps?.mcp),
    skills: Boolean(caps?.skills),
    resume: Boolean(caps?.resume),
    fork: Boolean(caps?.fork),
    forkTurn: Boolean(caps?.forkTurn),
  };
}

function mapPermissions(items?: PermissionOption[]): PermissionInfo[] {
  if (!items?.length) return [];
  return items.map((opt) => ({
    id: opt.id,
    name: opt.name || opt.id,
    description: opt.description,
    mode: opt.mode,
    nextTurnOnly: opt.nextTurnOnly,
  }));
}

function mapProviderInfo(pc: ProviderCatalog): ProviderInfo {
  return {
    id: pc.id,
    name: pc.name || pc.id,
    type: pc.type,
    pluginId: pc.pluginId ?? "",
    contributionId: "",
    enabled: true,
    command: "",
    args: [],
    available: true,
    installed: true,
    path: "",
    version: "",
    reportsUsage: false,
    auth: "",
    capabilities: mapCapabilities(pc.capabilities),
  };
}

function mapCatalog(pc: ProviderCatalog): Catalog {
  const models: ModelInfo[] = (pc.models ?? []).map((m, index) => ({
    id: m.id,
    name: m.name || m.id,
    images: m.images,
    resolvedModel: m.resolvedModel,
    default: index === 0,
    efforts: m.efforts ?? [],
    defaultEffort: m.defaultEffort ?? "",
    fast: Boolean(m.fast),
    speeds: m.speeds,
  }));
  return {
    provider: pc.id,
    models,
    commands: pc.commands ?? [],
    permissions: mapPermissions(pc.permissions),
    legacyPermissions: pc.legacyPermissions
      ? mapPermissions(pc.legacyPermissions)
      : undefined,
    defaultPermission: pc.defaultPermission ?? "",
    policyPermissions: pc.policyPermissions,
    policyResolutions: pc.policyResolutions,
    capabilities: mapCapabilities(pc.capabilities),
  };
}

async function fetchComposerMeta(
  peer: PeerNodeConfig,
  rawRequest: RawApiCaller,
  queryClient: QueryClient,
  options?: {
    agentId?: string;
    provider?: string;
    force?: boolean;
    refresh?: boolean;
    providersOnly?: boolean;
    signal?: AbortSignal;
  },
): Promise<ComposerMeta | null> {
  const cache = cacheFor(queryClient, peer.nodeId);
  const { composerMetaCache, composerMetaInflight, knownAgentIds } = cache;
  const overview = queryClient.getQueryData<Overview>(["overview"]);
  const agents = overview?.agents ?? [];
  const targetAgentId =
    options?.agentId ||
    agents.find((a) => !a.archived)?.id ||
    agents[0]?.id ||
    knownAgentIds[0];
  if (!targetAgentId) return null;

  const provider = options?.provider ?? "";
  const refresh = options?.refresh === true;
  const cacheKey = `${peer.nodeId}:${targetAgentId}:${provider}`;
  const now = Date.now();
  if (!options?.force && !refresh) {
    const hit = composerMetaCache.get(cacheKey);
    if (hit && now - hit.at < COMPOSER_META_TTL_MS) {
      return hit.data;
    }
    // Generic /providers and provider-catalog lookups only read meta.providers,
    // so they can reuse any fresh composerMeta cached for this agent (or host
    // when no agent was pinned).
    if (!provider && (!options?.agentId || options?.providersOnly)) {
      const prefix = options?.agentId
        ? `${peer.nodeId}:${targetAgentId}:`
        : `${peer.nodeId}:`;
      for (const [key, entry] of composerMetaCache) {
        if (key.startsWith(prefix) && now - entry.at < COMPOSER_META_TTL_MS) {
          return entry.data;
        }
      }
    }
  }

  const inflightKey = refresh ? `${cacheKey}:refresh` : cacheKey;
  const inflight = !options?.force && composerMetaInflight.get(inflightKey);
  if (inflight) return inflight;

  const qs = new URLSearchParams();
  if (provider) qs.set("provider", provider);
  if (refresh) qs.set("refresh", "true");
  const query = qs.toString() ? `?${qs.toString()}` : "";
  const promise = rawRequest<ComposerMeta>(
    nodeSubPath(
      peer.nodeId,
      `/agents/${encodeURIComponent(targetAgentId)}/composer${query}`,
    ),
    undefined,
    "GET",
    options?.signal,
  )
    .then((data) => {
      if (refresh) {
        // Evict stale pre-refresh snapshots for this node so subsequent
        // non-refresh provider/model reads cannot snap back to old catalogs.
        const nodePrefix = `${peer.nodeId}:`;
        for (const key of [...composerMetaCache.keys()]) {
          if (key.startsWith(nodePrefix)) composerMetaCache.delete(key);
        }
      }
      if (composerMetaCache.size >= MAX_COMPOSER_META_ENTRIES) {
        const oldest = composerMetaCache.keys().next().value;
        if (oldest !== undefined) composerMetaCache.delete(oldest);
      }
      composerMetaCache.set(cacheKey, { data, at: Date.now() });
      return data;
    })
    .catch((err) => {
      if (refresh) throw err;
      // Preserve existing React Query cache & retries on transient network/5xx
      // errors instead of caching an empty provider catalog for 60s-5m.
      const status =
        typeof (err as { status?: unknown })?.status === "number"
          ? ((err as { status: number }).status)
          : 0;
      if (status === 404 || status === 403 || status === 426) {
        return null;
      }
      throw err;
    })
    .finally(() => {
      composerMetaInflight.delete(inflightKey);
    });
  composerMetaInflight.set(inflightKey, promise);
  return promise;
}

function findCachedRootRun(
  { cachedRuns }: PeerCache,
  queryClient: QueryClient,
  chatId: string | undefined,
  runId: string,
): Run | undefined {
  const hit = cachedRuns.get(runId);
  if (hit) return hit;
  if (!chatId) return undefined;
  const chatData = queryClient.getQueryData<InfiniteData<ChatView>>([
    "chat",
    chatId,
  ]);
  for (const page of chatData?.pages ?? []) {
    const found = page.runs.find((r) => r.id === runId);
    if (found) return found;
  }
  return undefined;
}

export interface PreparePeerOverviewOptions {
  requestedFrom?: Pick<Overview, "cursor" | "syncCursor">;
  includesRuns?: boolean;
  includesRequests?: boolean;
  includesProjects?: boolean;
}

// Directory snapshots and live responses share normalization and routing metadata.
export function preparePeerOverview(
  raw: PeerNodeOverview,
  node: NodeDescriptor,
  client: QueryClient,
  options?: PreparePeerOverviewOptions,
): Overview {
  const prevOverview = client.getQueryData<Overview>(["overview"]);
  const canWorkspace =
    node.accessLevel === "workspace" || node.accessLevel === "admin";
  const epoch = prevOverview?.syncCursor?.epoch;
  const requested = options?.requestedFrom?.syncCursor;
  if (
    requested?.epoch && epoch && requested.epoch !== epoch &&
    raw.syncCursor?.epoch === requested.epoch
  ) {
    return prevOverview;
  }
  // A full refresh also sets reset if incremental history was pruned.
  // Accept a rewind only when the host confirms a lower cursor and local
  // progress has not changed while the request was in flight.
  const timelineChanged = Boolean(
    (raw.reset &&
      requested?.epoch &&
      raw.cursor < requested.sequence &&
      raw.syncCursor?.epoch === requested.epoch &&
      raw.syncCursor.sequence === raw.cursor &&
      options?.requestedFrom?.cursor === prevOverview?.cursor) ||
    (epoch && raw.syncCursor?.epoch && epoch !== raw.syncCursor.epoch),
  );
  if (prevOverview && raw.cursor < prevOverview.cursor && !timelineChanged) {
    return prevOverview;
  }
  if (timelineChanged) {
    clearPeerCache(client);
    resetProgressRevisions(node.nodeId);
    // Chat pages stay fresh for several minutes, even if an older backup
    // reused their IDs. Discard stale pages and refetch only active views.
    const history = new Set([
      "chat", "session", "agent-topics", "comparison", "delegations",
      "run", "run-steps", "attention-decision-context",
    ]);
    void client.resetQueries({
      predicate: ({ queryKey: [key] }) =>
        typeof key === "string" && history.has(key),
    });
  }
  const cache = cacheFor(client, node.nodeId);
  const prevRunsById = new Map(
    (timelineChanged ? [] : (prevOverview?.runs ?? [])).map((r) => [r.id, r]),
  );
  const isIncremental = Boolean(
    raw.incremental && !raw.reset && !timelineChanged && prevOverview,
  );

  let agents: Agent[];
  let projects: Project[];
  let chats = raw.chats ?? [];
  let conversations = raw.conversations ?? [];

  if (isIncremental && prevOverview) {
    if (raw.noChanges) {
      agents = prevOverview.agents;
      projects = !canWorkspace
        ? []
        : raw.projects !== undefined
          ? raw.projects
          : prevOverview.projects;
      chats = prevOverview.chats;
      conversations = prevOverview.conversations;
    } else {
      const agentsRefreshed =
        raw.allAgentIds !== undefined || Boolean(raw.agents?.length);
      agents = agentsRefreshed
        ? (raw.agents ?? []).map(normalizeAgent)
        : prevOverview.agents;
      if (!canWorkspace) {
        projects = [];
      } else if (raw.projects !== undefined) {
        projects = raw.projects;
      } else if (agentsRefreshed && options?.includesProjects) {
        projects = [];
      } else {
        projects = prevOverview.projects;
      }

      if (raw.allChatIds !== undefined || raw.chats?.length) {
        const keepChats =
          raw.allChatIds !== undefined ? new Set(raw.allChatIds) : undefined;
        const chatById = new Map(
          prevOverview.chats
            .filter((c) => !keepChats || keepChats.has(c.id))
            .map((c) => [c.id, c]),
        );
        for (const ch of raw.chats ?? []) {
          chatById.set(ch.id, ch);
        }
        chats = Array.from(chatById.values()).sort((a, b) =>
          (b.updatedAt ?? "").localeCompare(a.updatedAt ?? "") ||
          a.id.localeCompare(b.id),
        );
      } else {
        chats = prevOverview.chats;
      }

      if (raw.allConversationIds !== undefined || raw.conversations?.length) {
        const keepConvs =
          raw.allConversationIds !== undefined
            ? new Set(raw.allConversationIds)
            : undefined;
        const convById = new Map(
          prevOverview.conversations
            .filter((cv) => !keepConvs || keepConvs.has(cv.id))
            .map((cv) => [cv.id, cv]),
        );
        for (const cv of raw.conversations ?? []) {
          convById.set(cv.id, cv);
        }
        conversations = Array.from(convById.values()).sort((a, b) =>
          (b.messageAt ?? "").localeCompare(a.messageAt ?? "") ||
          a.id.localeCompare(b.id),
        );
      } else {
        conversations = prevOverview.conversations;
      }
    }
  } else {
    agents = (raw.agents ?? []).map(normalizeAgent);
    if (!canWorkspace) {
      projects = [];
    } else if (raw.projects !== undefined) {
      projects = raw.projects;
    } else if (timelineChanged || raw.reset || options?.includesProjects) {
      projects = [];
    } else {
      projects = prevOverview?.projects ?? [];
    }
  }

  const rawRuns =
    raw.runs !== undefined
      ? raw.runs
      : options?.includesRuns || timelineChanged
        ? []
        : undefined;
  const runs =
    rawRuns !== undefined
      ? rawRuns.map((r) =>
          normalizeRun(
            r,
            prevRunsById.get(r.id) ?? cache.cachedRuns.get(r.id),
          ),
        )
      : (prevOverview?.runs ?? []);
  cache.knownAgentIds = agents.filter((a) => !a.archived).map((a) => a.id);
  if (!cache.knownAgentIds.length) cache.knownAgentIds = agents.map((a) => a.id);
  cache.knownChatAgents = new Map(chats.map((c) => [c.id, c.agentId]));
  rememberRunsAndSessions(cache, runs);

  const rawRequests =
    raw.requests !== undefined
      ? raw.requests
      : options?.includesRequests || timelineChanged
        ? []
        : undefined;
  const requests =
    rawRequests !== undefined
      ? rawRequests
          .filter((req) => req.status === "pending")
          .map(normalizeRequest)
      : (prevOverview?.requests ?? []);

  const overview: Overview = {
    cursor: timelineChanged
      ? (raw.cursor ?? 0)
      : Math.max(raw.cursor ?? 0, prevOverview?.cursor ?? 0),
    syncCursor: raw.syncCursor ?? (timelineChanged ? undefined : prevOverview?.syncCursor),
    agents,
    projects,
    chats,
    conversations,
    runs,
    requests,
    delegationSettings: raw.delegationSettings ?? {
      defaultPolicy: "none",
    },
    permissionSettings: raw.permissionSettings
      ? { ...raw.permissionSettings, needsSetup: false }
      : { defaultMode: "auto", needsSetup: false },
    questionSettings: { timeoutSeconds: 0 },
    autoRetrySettings: {
      enabled: true,
      maxTransientRetries: 5,
      waitForUsageReset: true,
    },
    guardrailSettings: { enabled: true },
    keepAwakeSettings: { enabled: true, mode: "remote_ac" },
    changeActionSettings: raw.changeActionSettings ?? {
      customized: false,
      actions: [],
    },
    dataDir: "",
    homeDir: "",
    deviceId: raw.node?.nodeId ?? node.nodeId,
    deviceName: raw.node?.name ?? node.name,
    platform: "",
  };
  return overview;
}

export async function peerApi<T>(
  peer: PeerNodeConfig,
  path: string,
  body: unknown,
  method: string | undefined,
  signal: AbortSignal | undefined,
  rawRequest: RawApiCaller,
  queryClient: QueryClient,
): Promise<T> {
  const cache = cacheFor(queryClient, peer.nodeId);
  const { cachedRuns, cachedSessions, knownChatAgents } = cache;
  // Already explicitly node-scoped (e.g. NodeAgentForm).
  if (path.startsWith("/nodes/")) {
    return rawRequest<T>(path, body, method, signal);
  }

  const httpMethod = method ?? (body === undefined ? "GET" : "POST");
  const parsed = new URL(path, "http://localhost");
  const pathname = parsed.pathname;
  const params = parsed.searchParams;
  const isAdmin = peer.node.accessLevel === "admin";
  const canWorkspace = ["workspace", "admin"].includes(peer.node.accessLevel);
  const canFiles = peer.node.features?.includes("fs_v1") && canWorkspace;

  // 1. Overview (request lightweight runs+requests without per-run step-count scans,
  // and pass incremental cursor when a prior epoch snapshot is already cached).
  if (httpMethod === "GET" && pathname === "/overview") {
    const prevOverview = queryClient.getQueryData<Overview>(["overview"]);
    const prevEpoch = prevOverview?.syncCursor?.epoch;
    const prevSeq = prevOverview?.syncCursor?.sequence ?? prevOverview?.cursor ?? 0;
    const overviewQuery =
      prevEpoch && prevSeq > 0
        ? `/overview?runs=1&requests=1&after=${encodeURIComponent(String(prevSeq))}&epoch=${encodeURIComponent(prevEpoch)}`
        : "/overview?runs=1&requests=1";
    const raw = await rawRequest<PeerNodeOverview>(
      nodeSubPath(peer.nodeId, overviewQuery),
      undefined,
      "GET",
      signal,
    );
    if (signal?.aborted) throw signal.reason;
    // A response from before a restore can have a higher cursor and even
    // the same epoch. Its cache was retired when the reset was applied.
    if (peerCaches.get(queryClient) !== cache) {
      const current = queryClient.getQueryData<Overview>(["overview"]);
      if (current) return current as T;
    }
    return preparePeerOverview(raw, peer.node, queryClient, {
      requestedFrom: prevOverview,
      includesRuns: true,
      includesRequests: true,
      includesProjects: canWorkspace,
    }) as T;
  }

  // 2. Chat page
  const chatMatch = pathname.match(/^\/chats\/([^/]+)$/);
  if (httpMethod === "GET" && chatMatch) {
    const chatId = decodeURIComponent(chatMatch[1]);
    const rawPage = await rawRequest<ChatView>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    );
    signal?.throwIfAborted();
    const page: ChatView = {
      ...rawPage,
      sessions: (rawPage.sessions ?? []).map(normalizeSession),
      entries: rawPage.entries ?? [],
      runs: (rawPage.runs ?? []).map((r) => normalizeRun(r)),
      requests: (rawPage.requests ?? []).map(normalizeRequest),
      comparisons: rawPage.comparisons ?? [],
    };
    syncPeerPage(queryClient, cache, page, { chatId });
    return page as T;
  }

  // 2b. Agent aggregated topics page
  const agentTopicsMatch = pathname.match(/^\/agents\/([^/]+)\/topics$/);
  if (httpMethod === "GET" && agentTopicsMatch) {
    const rawPage = await rawRequest<AgentTopicsView>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    );
    signal?.throwIfAborted();
    const topicPreviews = rawPage.topicPreviews
      ? Object.fromEntries(
          Object.entries(rawPage.topicPreviews).map(([sid, list]) => [
            sid,
            (list ?? []).map((r) => normalizeRun(r)),
          ]),
        )
      : undefined;
    const chats = rawPage.chats ?? [];
    const chatTitleById = new Map(chats.map((c) => [c.id, c.title]));
    const page: AgentTopicsView = {
      ...rawPage,
      chats,
      sessions: (rawPage.sessions ?? []).map((s) => {
        const normalized = normalizeSession(s);
        if (normalized.kind === "main" && !normalized.title) {
          const fallbackTitle = chatTitleById.get(normalized.chatId);
          if (fallbackTitle) return { ...normalized, title: fallbackTitle };
        }
        return normalized;
      }),
      entries: rawPage.entries ?? [],
      runs: (rawPage.runs ?? []).map((r) => normalizeRun(r)),
      topicPreviews,
      requests: (rawPage.requests ?? []).map(normalizeRequest),
      comparisons: rawPage.comparisons ?? [],
    };
    syncPeerPage(queryClient, cache, page);
    return page as T;
  }

  // 3. Session runs page
  const sessionRunsMatch = pathname.match(/^\/sessions\/([^/]+)\/runs$/);
  if (httpMethod === "GET" && sessionRunsMatch) {
    const sessionId = decodeURIComponent(sessionRunsMatch[1]);
    const canCoalesceSessionInfo =
      (!params.get("before") || params.get("before") === "0") &&
      !params.get("after");
    const fetchPromise = rawRequest<PeerSessionRunsResponse>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    ).then((rawPage) => {
      signal?.throwIfAborted();
      const page: PeerSessionRunsResponse = {
        ...rawPage,
        runs: (rawPage.runs ?? []).map((r) => normalizeRun(r)),
        requests: (rawPage.requests ?? []).map(normalizeRequest),
        session: rawPage.session ? normalizeSession(rawPage.session) : undefined,
        queuedRuns: rawPage.queuedRuns?.map((r) => normalizeRun(r)),
      };
      syncPeerPage(queryClient, cache, page, { sessionId });
      return page;
    });
    if (canCoalesceSessionInfo) {
      cache.inflightSessionRuns.set(sessionId, fetchPromise);
    }
    try {
      return (await fetchPromise) as T;
    } finally {
      if (cache.inflightSessionRuns.get(sessionId) === fetchPromise) {
        cache.inflightSessionRuns.delete(sessionId);
      }
    }
  }

  // 4. Session view (synthesized from /sessions/{id}/runs + root run; coalesces
  // with concurrent or already-cached initial /sessions/{id}/runs to save 1 RTT).
  const sessionInfoMatch = pathname.match(/^\/sessions\/([^/]+)$/);
  if (httpMethod === "GET" && sessionInfoMatch) {
    const sessionId = decodeURIComponent(sessionInfoMatch[1]);
    let page: PeerSessionRunsResponse | undefined;
    const inflight = cache.inflightSessionRuns.get(sessionId);
    if (inflight) {
      page = await inflight.catch(() => undefined);
      signal?.throwIfAborted();
    }
    if (!page && !cachedSessions.has(sessionId)) {
      const rawPage = await rawRequest<PeerSessionRunsResponse>(
        nodeSubPath(
          peer.nodeId,
          `/sessions/${encodeURIComponent(sessionId)}/runs?before=0&limit=1&toolOutput=lazy&steps=lazy`,
        ),
        undefined,
        "GET",
        signal,
      );
      signal?.throwIfAborted();
      page = {
        ...rawPage,
        runs: (rawPage.runs ?? []).map((r) => normalizeRun(r)),
        requests: (rawPage.requests ?? []).map(normalizeRequest),
        session: rawPage.session ? normalizeSession(rawPage.session) : undefined,
      };
      syncPeerPage(queryClient, cache, page, { sessionId });
    }

    const overview = queryClient.getQueryData<Overview>(["overview"]);
    const conv = overview?.conversations.find((c) => c.id === sessionId);
    const baseSession: Session = page?.session ??
      cachedSessions.get(sessionId) ?? {
        id: sessionId,
        chatId: conv?.chatId ?? "",
        agentId: conv?.agentId ?? "",
        kind: conv?.kind ?? "topic",
        title: conv?.title ?? "",
        nativeId: "",
        selection: { provider: "", model: "", effort: "", fast: false },
        createdAt: conv?.createdAt ?? "",
        evidences: conv?.evidences,
        roots: [],
        primaryRootId: conv?.primaryRootId ?? "",
      };
    const parentChatTitle =
      baseSession.kind === "main" && !baseSession.title
        ? conv?.title ||
          overview?.chats.find((c) => c.id === baseSession.chatId)?.title ||
          ""
        : "";
    const session: Session = parentChatTitle
      ? { ...baseSession, title: parentChatTitle }
      : baseSession;

    let root: Run | undefined;
    if (session.agentId) {
      const agentData = queryClient.getQueryData<InfiniteData<AgentTopicsView>>(
        ["agent-topics", session.agentId],
      );
      for (const agentPage of agentData?.pages ?? []) {
        const entry = agentPage.entries.find((e) => e.sessionId === sessionId);
        if (entry) {
          root =
            agentPage.runs.find((r) => r.id === entry.runId) ??
            cachedRuns.get(entry.runId);
          if (root) break;
        }
      }
    }
    if (!root && session.chatId) {
      const chatData = queryClient.getQueryData<InfiniteData<ChatView>>([
        "chat",
        session.chatId,
      ]);
      for (const chatPage of chatData?.pages ?? []) {
        const entry = chatPage.entries.find((e) => e.sessionId === sessionId);
        if (entry) {
          root =
            chatPage.runs.find((r) => r.id === entry.runId) ??
            cachedRuns.get(entry.runId);
          if (root) break;
        }
      }
    }
    if (!root && page && !page.nextBefore && page.runs.length > 0) {
      root = page.runs[0];
    }

    let source: TopicSource | undefined;
    if (session.sourceRunId) {
      let src = findCachedRootRun(cache, queryClient, session.chatId, session.sourceRunId);
      if (!src) {
        const fetched = await rawRequest<Run>(
          nodeSubPath(
            peer.nodeId,
            `/runs/${encodeURIComponent(session.sourceRunId)}?toolOutput=lazy`,
          ),
          undefined,
          "GET",
          signal,
        ).catch(() => undefined);
        if (fetched) {
          src = normalizeRun(fetched);
          cachedRuns.set(src.id, src);
        }
      }
      if (src) {
        source = {
          message: {
            id: src.id,
            input: src.input,
            attachments: src.attachments ?? [],
            references: src.references,
            quote: src.quote,
            createdAt: src.createdAt,
          },
          items: src.items ?? [],
          finishedAt: src.finishedAt ?? src.createdAt,
        };
      }
    }
    const view: SessionView = { session, root, source };
    return view as T;
  }

  // 4c. Session inherited runs (read-only ancestor context for forked Topics)
  const inheritedMatch = pathname.match(/^\/sessions\/([^/]+)\/inherited-runs$/);
  if (httpMethod === "GET" && inheritedMatch) {
    const res = await rawRequest<{
      runs?: Run[];
      total?: number;
      truncated?: boolean;
    }>(nodeSubPath(peer.nodeId, path), undefined, "GET", signal);
    const runs = (res.runs ?? []).map((item) => normalizeRun(item));
    return {
      runs,
      total: res.total ?? runs.length,
      truncated: Boolean(res.truncated),
    } as T;
  }

  // 4d. Fork session into a new context-inheriting Topic
  const forkMatch = pathname.match(/^\/sessions\/([^/]+)\/fork$/);
  if (httpMethod === "POST" && forkMatch) {
    const view = await rawRequest<SessionView>(
      nodeSubPath(peer.nodeId, path),
      body ?? {},
      "POST",
      signal,
    );
    const session = normalizeSession(view.session);
    const root = view.root ? normalizeRun(view.root) : undefined;
    rememberRunsAndSessions(cache, root ? [root] : [], [session]);
    void queryClient.invalidateQueries({ queryKey: ["overview"] });
    if (session.chatId) {
      void queryClient.invalidateQueries({
        queryKey: ["chat", session.chatId],
      });
    }
    return { ...view, session, root } as T;
  }

  // 5. Comparisons view
  const comparisonMatch = pathname.match(/^\/comparisons\/([^/]+)$/);
  if (httpMethod === "GET" && comparisonMatch) {
    const res = await rawRequest<PeerComparison>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    );
    signal?.throwIfAborted();
    const reqs = (res.requests ?? []).map(normalizeRequest);
    if (peerCaches.get(queryClient) === cache)
      mergeOverviewRequests(queryClient, reqs);
    const results = (res.results ?? []).map((item) => ({
      ...item,
      session: normalizeSession(item.session),
      run: normalizeRun(item.run),
      requests: reqs.filter((req) => req.runId === item.run.id),
    }));
    return results as T;
  }

  // 5b. Single run fetch
  const runMatch = pathname.match(/^\/runs\/([^/]+)$/);
  if (httpMethod === "GET" && runMatch) {
    const run = await rawRequest<Run>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    );
    const normalized = normalizeRun(run);
    rememberRunsAndSessions(cache, [normalized]);
    return normalized as T;
  }

  // 6. Send message
  if (httpMethod === "POST" && pathname === "/messages") {
    const payload = ensureCommandId(body) as Record<string, unknown>;
    const res = await rawRequest<Receipt | Run>(
      nodeSubPath(peer.nodeId, "/messages"),
      payload,
      "POST",
      signal,
    );
    if ("sequence" in res) return res as T;
    const receipt = res as Receipt;
    const now = new Date().toISOString();
    const commandId =
      typeof payload.commandId === "string" ? payload.commandId : "";
    const runId = receipt.runId || receipt.id;
    if (runId && commandId) {
      rememberRunSendKey(runId, commandId);
    }
    const chatId =
      receipt.chatId || (typeof payload.chatId === "string" ? payload.chatId : "");
    const sessionId =
      receipt.sessionId ||
      (typeof payload.sessionId === "string" ? payload.sessionId : "");
    const overview =
      typeof queryClient.getQueryData === "function"
        ? queryClient.getQueryData<Overview>(["overview"])
        : undefined;
    const agentId =
      (typeof payload.agentId === "string" && payload.agentId) ||
      (chatId ? knownChatAgents.get(chatId) : undefined) ||
      overview?.chats?.find((c) => c.id === chatId)?.agentId ||
      "";
    const optId = commandId ? optimisticRunId(commandId) : "";

    let existingReal: Run | undefined = cachedRuns.get(runId);
    if (existingReal && existingReal.sequence <= 0) existingReal = undefined;
    let optimisticMatch: Run | undefined;
    let maxSeq = 0;
    const inspectRun = (r: Run) => {
      if (r.id === runId && r.sequence > 0) {
        existingReal = existingReal ? mergeRunSnapshot(r, existingReal) : r;
      } else if (optId && r.id === optId) {
        optimisticMatch = r;
      }
      if (!isOptimisticRunId(r.id) && r.sequence > maxSeq) {
        maxSeq = r.sequence;
      }
    };
    for (const r of overview?.runs ?? []) {
      if (
        (chatId && r.chatId === chatId) ||
        (sessionId && r.sessionId === sessionId) ||
        r.id === runId ||
        (optId && r.id === optId)
      ) {
        inspectRun(r);
      }
    }
    if (typeof queryClient.getQueryCache === "function") {
      const scanPages = (
        queryKey: readonly unknown[],
        includeEntries = false,
      ) => {
        for (const q of queryClient.getQueryCache().findAll({ queryKey })) {
          const data = q.state.data as
            | InfiniteData<{
                runs?: Run[];
                entries?: Array<{ sequence: number; runId?: string }>;
              }>
            | undefined;
          for (const page of data?.pages ?? []) {
            for (const r of page.runs ?? []) inspectRun(r);
            if (includeEntries) {
              for (const entry of page.entries ?? []) {
                if (
                  !isOptimisticRunId(entry.runId) &&
                  entry.sequence > maxSeq
                ) {
                  maxSeq = entry.sequence;
                }
              }
            }
          }
        }
      };
      if (chatId) scanPages(["chat", chatId], true);
      if (sessionId) scanPages(["session", sessionId, "runs"]);
      if (agentId) scanPages(["agent-topics", agentId], true);
    }

    if (existingReal) {
      return (
        commandId && !existingReal.commandId
          ? { ...existingReal, commandId }
          : existingReal
      ) as T;
    }

    const operation =
      typeof payload.operation === "string" && payload.operation
        ? payload.operation
        : undefined;
    const delivery =
      typeof payload.delivery === "string" && payload.delivery
        ? payload.delivery
        : undefined;
    const steerRunId =
      typeof payload.steerRunId === "string" && payload.steerRunId
        ? payload.steerRunId
        : undefined;
    const afterRunIds =
      Array.isArray(payload.afterRunIds) && payload.afterRunIds.length > 0
        ? (payload.afterRunIds as string[])
        : undefined;
    const sessionBusyInOverview =
      operation !== "topic" &&
      Boolean(sessionId) &&
      Boolean(
        overview?.runs?.some(
          (r) =>
            r.sessionId === sessionId &&
            !isOptimisticRunId(r.id) &&
            (ACTIVE_STATUSES.has(r.status) || r.status === "queued"),
        ),
      );
    const status =
      receipt.status === "queued" ||
      Boolean(steerRunId) ||
      delivery === "steer" ||
      delivery === "queue" ||
      Boolean(afterRunIds?.length) ||
      sessionBusyInOverview
        ? "queued"
        : "starting";
    const normalized: Run = {
      id: runId,
      ...(commandId ? { commandId } : {}),
      chatId,
      sessionId,
      agentId,
      status,
      sequence: maxSeq + 1,
      input: typeof payload.text === "string" ? payload.text : "",
      attachments: optimisticMatch?.attachments ?? [],
      handoff: false,
      selection: (payload.selection as Run["selection"]) ?? {
        provider: "",
        model: "",
        effort: "",
        fast: false,
      },
      items: [],
      createdAt: optimisticMatch?.createdAt || now,
      ...(operation ? { operation } : {}),
      ...(delivery ? { delivery } : {}),
      ...(steerRunId ? { steerRunId } : {}),
      ...(afterRunIds ? { afterRunIds } : {}),
      ...(Array.isArray(payload.references) && payload.references.length > 0
        ? { references: payload.references as Reference[] }
        : {}),
      ...(payload.quote ? { quote: payload.quote as MessageQuote } : {}),
      ...(payload.quiet ? { quiet: true } : {}),
    };
    return normalized as T;
  }

  // 7. Peer command mutations requiring UUID commandId
  if (
    httpMethod === "POST" &&
    (pathname === "/comparisons" ||
      pathname === "/delegations" ||
      /^\/runs\/[^/]+\/(queue|pause|retry|resume|stop|resolve|approvals|permission)$/.test(
        pathname,
      ) ||
      /^\/requests\/[^/]+\/(answer|cancel-timeout)$/.test(pathname) ||
      /^\/sessions\/[^/]+\/queue\/resume$/.test(pathname))
  ) {
    const res = await rawRequest<T>(
      nodeSubPath(peer.nodeId, path),
      ensureCommandId(body),
      "POST",
      signal,
    );
    if (
      /^\/requests\/[^/]+\/answer$/.test(pathname) ||
      /^\/runs\/[^/]+\/approvals$/.test(pathname)
    ) {
      const prevOverview = queryClient.getQueryData<Overview>(["overview"]);
      const reqMatch = pathname.match(/^\/requests\/([^/]+)\/answer$/);
      const runApprovalMatch = pathname.match(/^\/runs\/([^/]+)\/approvals$/);
      let targetChatId: string | undefined;
      let targetSessionId: string | undefined;
      let targetAgentId: string | undefined;
      if (reqMatch) {
        const answeredId = decodeURIComponent(reqMatch[1]);
        const matchedReq = prevOverview?.requests.find((r) => r.id === answeredId);
        targetChatId = matchedReq?.chatId;
        targetSessionId = matchedReq?.sessionId;
        targetAgentId = targetChatId ? knownChatAgents.get(targetChatId) : undefined;
        queryClient.setQueryData<Overview>(["overview"], (old) =>
          old
            ? {
                ...old,
                requests: old.requests.filter((r) => r.id !== answeredId),
              }
            : old,
        );
      } else if (runApprovalMatch) {
        const runId = decodeURIComponent(runApprovalMatch[1]);
        const matchedRun =
          prevOverview?.runs.find((r) => r.id === runId) ??
          cachedRuns.get(runId);
        targetChatId = matchedRun?.chatId;
        targetSessionId = matchedRun?.sessionId;
        targetAgentId = matchedRun?.agentId;
        // Optimistically clear pending approval requests for this run so the
        // approval card dismisses immediately instead of waiting a second RTT.
        const allowFlag =
          body &&
          typeof body === "object" &&
          !Array.isArray(body) &&
          (body as Record<string, unknown>).allow === true;
        if (allowFlag) {
          queryClient.setQueryData<Overview>(["overview"], (old) =>
            old
              ? {
                  ...old,
                  requests: old.requests.filter(
                    (r) => !(r.runId === runId && r.kind === "approval"),
                  ),
                }
              : old,
          );
        }
      }
      void queryClient.invalidateQueries({
        queryKey: targetChatId ? ["chat", targetChatId] : ["chat"],
      });
      void queryClient.invalidateQueries({
        queryKey: targetAgentId ? ["agent-topics", targetAgentId] : ["agent-topics"],
      });
      void queryClient.invalidateQueries({
        queryKey: targetSessionId ? ["session", targetSessionId] : ["session"],
      });
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
    }
    return res;
  }

  // 8-9. Cleared / Sync Mutations / Typing
  if (httpMethod === "POST" && pathname === "/sessions/cleared") {
    const items =
      body && typeof body === "object" && "items" in body
        ? (body as { items: unknown[] }).items
        : [];
    if (!items.length || !peer.node.online) return true as T;
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, "/sessions/cleared"),
      { items },
      "POST",
      signal,
    );
  }
  if (httpMethod === "POST" && pathname === "/sync/mutations") {
    if (!peer.node.online) {
      throw new Error("Peer offline");
    }
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, "/sync/mutations"),
      body,
      "POST",
      signal,
    );
  }
  if (httpMethod === "POST" && /^\/sessions\/[^/]+\/typing$/.test(pathname)) {
    return {} as T;
  }

  // 12. Providers (from composerMeta — works for chat/workspace/admin!)
  if (httpMethod === "GET" && pathname === "/providers") {
    const meta = await fetchComposerMeta(peer, rawRequest, queryClient);
    if (meta?.providers?.length) {
      return meta.providers.map(mapProviderInfo) as T;
    }
    if (isAdmin) {
      const items = await rawRequest<
        Array<{
          id: string;
          name: string;
          type: string;
          available: boolean;
          capabilities?: ProviderCapabilities;
        }>
      >(nodeSubPath(peer.nodeId, "/providers"), undefined, "GET", signal);
      return items.map(
        (item): ProviderInfo => ({
          id: item.id,
          name: item.name || item.id,
          type: item.type,
          pluginId: "",
          contributionId: "",
          enabled: item.available,
          command: "",
          args: [],
          available: item.available,
          installed: item.available,
          path: "",
          version: "",
          reportsUsage: false,
          auth: "",
          capabilities: item.capabilities ?? mapCapabilities(undefined),
        }),
      ) as T;
    }
    return [] as T;
  }

  // 13. Provider models catalog
  const modelsMatch = pathname.match(/^\/providers\/([^/]+)\/models$/);
  if (httpMethod === "GET" && modelsMatch) {
    const providerId = decodeURIComponent(modelsMatch[1]);
    const refresh = params.get("refresh") === "true";
    if (refresh) {
      if (!peer.node.online) {
        throw Object.assign(
          new Error("Target computer is offline and cannot refresh models."),
          { status: 503 },
        );
      }
      if (!peer.node.features?.includes("model_refresh_v1")) {
        throw Object.assign(
          new Error(
            "Update Lever Desktop on this computer to refresh models remotely.",
          ),
          { status: 426, code: "model_refresh_unsupported" },
        );
      }
    }
    const cwd = (params.get("cwd") ?? "").trim();
    const matchedAgentId = cwd
      ? queryClient
          .getQueryData<Overview>(["overview"])
          ?.agents.find((a) => {
            const roots = a.profile?.roots ?? [];
            const primary =
              roots.find((r) => r.id === a.profile?.primaryRootId) ??
              roots[0];
            return primary?.path === cwd || roots.some((r) => r.path === cwd);
          })?.id
      : undefined;
    const meta = await fetchComposerMeta(peer, rawRequest, queryClient, {
      agentId: matchedAgentId,
      provider: refresh ? providerId : undefined,
      force: refresh,
      refresh,
      providersOnly: !refresh,
      signal,
    });
    const catalog = meta?.providers?.find((p) => p.id === providerId);
    if (catalog) return mapCatalog(catalog) as T;

    if (isAdmin) {
      const q = refresh ? "?refresh=true" : "";
      const models = await rawRequest<ModelInfo[]>(
        nodeSubPath(
          peer.nodeId,
          `/providers/${encodeURIComponent(providerId)}/models${q}`,
        ),
        undefined,
        "GET",
        signal,
      );
      const fallback: Catalog = {
        provider: providerId,
        models: Array.isArray(models) ? models : [],
        permissions: [],
        defaultPermission: "",
        capabilities: mapCapabilities(undefined),
      };
      return fallback as T;
    }
    return null as T;
  }

  // 13b. Change quick actions settings
  if (pathname === "/settings/change-actions") {
    if (httpMethod === "GET") {
      try {
        return await rawRequest<T>(
          nodeSubPath(peer.nodeId, "/settings/change-actions"),
          undefined,
          "GET",
          signal,
        );
      } catch {
        return { customized: false, actions: [] } as T;
      }
    }
    if (httpMethod === "PUT" && isAdmin) {
      return rawRequest<T>(
        nodeSubPath(peer.nodeId, "/settings/change-actions"),
        body,
        "PUT",
        signal,
      );
    }
  }

  // 13c. Text generation routing settings & sanitized generator list
  if (pathname === "/settings/text-generation") {
    if (httpMethod === "GET") {
      try {
        return await rawRequest<T>(
          nodeSubPath(peer.nodeId, "/settings/text-generation"),
          undefined,
          "GET",
          signal,
        );
      } catch {
        return {
          default: { mode: "auto" },
          nativeTitlePriority: "generator_first",
          fallbackToRuntime: false,
        } as T;
      }
    }
    if (httpMethod === "PUT" && isAdmin) {
      return rawRequest<T>(
        nodeSubPath(peer.nodeId, "/settings/text-generation"),
        body,
        "PUT",
        signal,
      );
    }
  }
  // 13d. Terminal shell settings
  if (pathname === "/settings/terminal") {
    if (httpMethod === "GET") {
      try {
        return await rawRequest<T>(
          nodeSubPath(peer.nodeId, "/settings/terminal"),
          undefined,
          "GET",
          signal,
        );
      } catch {
        return { shell: "", available: [] } as T;
      }
    }
    if (httpMethod === "PUT" && isAdmin) {
      return rawRequest<T>(
        nodeSubPath(peer.nodeId, "/settings/terminal"),
        body,
        "PUT",
        signal,
      );
    }
  }
  // 13e. Secret providers (1Password) & ephemeral session secrets
  if (pathname === "/settings/secrets") {
    if (httpMethod === "GET") {
      if (!isAdmin) {
        return {
          config: { onePassword: { enabled: false, mode: "desktop" } },
          onePassword: { cliInstalled: false, ready: false },
        } as T;
      }
      try {
        return await rawRequest<T>(
          nodeSubPath(peer.nodeId, "/settings/secrets"),
          undefined,
          "GET",
          signal,
        );
      } catch {
        return {
          config: { onePassword: { enabled: false, mode: "desktop" } },
          onePassword: { cliInstalled: false, ready: false },
        } as T;
      }
    }
    if (httpMethod === "PUT" && isAdmin) {
      return rawRequest<T>(
        nodeSubPath(peer.nodeId, "/settings/secrets"),
        body,
        "PUT",
        signal,
      );
    }
  }
  if (
    pathname === "/settings/secrets/1password/test" &&
    httpMethod === "POST" &&
    isAdmin
  ) {
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, "/settings/secrets/1password/test"),
      body,
      "POST",
      signal,
    );
  }
  if (pathname === "/secrets/ephemeral" && httpMethod === "POST") {
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, "/secrets/ephemeral"),
      body,
      "POST",
      signal,
    );
  }
  const stagedSecretMatch = pathname.match(/^\/secrets\/ephemeral\/([^/]+)$/);
  if (stagedSecretMatch && httpMethod === "DELETE") {
    return rawRequest<T>(
      nodeSubPath(
        peer.nodeId,
        `/secrets/ephemeral/${encodeURIComponent(stagedSecretMatch[1])}`,
      ),
      undefined,
      "DELETE",
      signal,
    );
  }
  const sessionSecretMatch = pathname.match(
    /^\/sessions\/([^/]+)\/secrets\/([^/]+)$/,
  );
  if (sessionSecretMatch && httpMethod === "DELETE") {
    return rawRequest<T>(
      nodeSubPath(
        peer.nodeId,
        `/sessions/${encodeURIComponent(sessionSecretMatch[1])}/secrets/${encodeURIComponent(sessionSecretMatch[2])}`,
      ),
      undefined,
      "DELETE",
      signal,
    );
  }
  if (pathname === "/mcp-servers/discover" && httpMethod === "GET") {
    return [] as T;
  }
  if (pathname === "/automation/environment" && httpMethod === "GET") {
    if (!isAdmin) {
      return { os: "", npxAvailable: false, cuaDriverAvailable: false } as T;
    }
    try {
      return await rawRequest<T>(
        nodeSubPath(peer.nodeId, "/automation/environment"),
        undefined,
        "GET",
        signal,
      );
    } catch {
      return { os: "", npxAvailable: false, cuaDriverAvailable: false } as T;
    }
  }
  if (
    (pathname === "/automation/browser-cli" ||
      pathname === "/automation/browser-cli/token") &&
    httpMethod === "PUT"
  ) {
    if (!isAdmin) {
      throw Object.assign(new Error("Admin permission required"), {
        status: 403,
      });
    }
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, pathname),
      body,
      "PUT",
      signal,
    );
  }
  if (pathname === "/automation/open-chrome" && httpMethod === "POST") {
    if (!isAdmin) {
      throw Object.assign(new Error("Admin permission required"), {
        status: 403,
      });
    }
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, pathname),
      body,
      "POST",
      signal,
    );
  }
  if (
    pathname === "/automation/ego/setup" &&
    (httpMethod === "GET" || httpMethod === "POST")
  ) {
    if (!isAdmin) {
      if (httpMethod === "GET") return { phase: "idle" } as T;
      throw Object.assign(new Error("Admin permission required"), {
        status: 403,
      });
    }
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, pathname),
      httpMethod === "POST" ? body : undefined,
      httpMethod,
      signal,
    );
  }
  if (pathname === "/browser/status" && httpMethod === "GET") {
    if (!isAdmin) {
      return {
        enabled: false,
        mode: "off",
        ready: false,
        connected: false,
        os: "",
        reasonCode: "forbidden",
      } as T;
    }
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, `/browser/status${parsed.search}`),
      undefined,
      "GET",
      signal,
    );
  }
  if (pathname === "/browser/sessions/ensure" && httpMethod === "POST") {
    if (!isAdmin) {
      throw Object.assign(new Error("Admin permission required"), {
        status: 403,
      });
    }
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, "/browser/sessions/ensure"),
      body,
      "POST",
      signal,
    );
  }
  if (pathname === "/text-generators" && httpMethod === "GET") {
    if (!isAdmin) return [] as T;
    try {
      return await rawRequest<T>(
        nodeSubPath(peer.nodeId, "/text-generators"),
        undefined,
        "GET",
        signal,
      );
    } catch {
      return [] as T;
    }
  }

  // 13d. Peer subscription quota & quick local stats overview
  if (httpMethod === "GET" && pathname === "/usage/overview") {
    if (!peer.node.online) {
      throw Object.assign(
        new Error("Target computer is offline and cannot report usage."),
        { status: 503, code: "host_offline" },
      );
    }
    if (
      Array.isArray(peer.node.features) &&
      peer.node.features.length > 0 &&
      !peer.node.features.includes("usage_v1")
    ) {
      throw Object.assign(
        new Error("Update Lever on this computer to view subscription usage."),
        { status: 426, code: "usage_unsupported" },
      );
    }
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    ).catch((err) => {
      if (
        err &&
        typeof err === "object" &&
        "status" in err &&
        (err.status === 404 || err.status === 501)
      ) {
        throw Object.assign(
          new Error("Update Lever on this computer to view subscription usage."),
          { status: 426, code: "usage_unsupported" },
        );
      }
      throw err;
    });
  }

  // 14. Starred models (GET derives from composer meta; PUT passes through and refreshes composer cache)
  if (httpMethod === "GET" && pathname === "/settings/starred-models") {
    const meta = await fetchComposerMeta(peer, rawRequest, queryClient);
    return (meta?.starredModels ?? {}) as T;
  }
  if (httpMethod === "PUT" && pathname === "/settings/starred-models") {
    const res = await rawRequest<T>(
      nodeSubPath(peer.nodeId, pathname),
      body,
      "PUT",
      signal,
    );
    invalidatePeerComposerCache(queryClient);
    return res;
  }

  // 15. Composer suggestions (slash skills + @file search)
  const suggestMatch = pathname.match(/^\/(agents|chats)\/([^/]+)\/suggestions$/);
  if (httpMethod === "GET" && suggestMatch) {
    const scopeKind = suggestMatch[1];
    const scopeId = decodeURIComponent(suggestMatch[2]);
    const agentId =
      scopeKind === "agents"
        ? scopeId
        : (knownChatAgents.get(scopeId) ??
          queryClient
            .getQueryData<Overview>(["overview"])
            ?.chats.find((c) => c.id === scopeId)?.agentId ??
          "");
    const kind = params.get("kind") ?? "";
    const query = (params.get("query") ?? "").trim().toLowerCase();
    const provider = params.get("provider") ?? "";

    if ((kind === "slash" || kind === "skill") && agentId) {
      const meta = await fetchComposerMeta(peer, rawRequest, queryClient, {
        agentId,
        provider,
      });
      const refs: Reference[] = (meta?.skills ?? [])
        .filter((ref) => {
          if (kind === "skill" && ref.kind !== "skill") return false;
          if (!query) return true;
          return (
            ref.name.toLowerCase().includes(query) ||
            (ref.description ?? "").toLowerCase().includes(query)
          );
        })
        .map((ref) => ({
          kind: ref.kind,
          name: ref.name,
          id: ref.id,
          path: ref.path ?? "",
          provider: ref.provider,
          description: ref.description,
          argumentHint: ref.argumentHint,
        }));
      return refs as T;
    }

    if (kind === "file" && agentId && canFiles) {
      const searchParams = new URLSearchParams({
        mode: "path",
        query: params.get("query") ?? "",
        limit: "40",
      });
      const sessionId = params.get("sessionId");
      const workingCopyId = params.get("workingCopyId");
      if (sessionId) searchParams.set("sessionId", sessionId);
      if (workingCopyId) searchParams.set("workingCopyId", workingCopyId);
      const found = await rawRequest<FileSearch>(
        nodeSubPath(
          peer.nodeId,
          `/agents/${encodeURIComponent(agentId)}/files/search?${searchParams}`,
        ),
        undefined,
        "GET",
        signal,
      ).catch((): FileSearch => ({ matches: [], truncated: false }));
      const overview = queryClient.getQueryData<Overview>(["overview"]);
      const agentRoots =
        overview?.agents.find((a) => a.id === agentId)?.profile.roots ?? [];
      const rootById = new Map(agentRoots.map((r) => [r.id, r.path]));
      const refs: Reference[] = (found.matches ?? []).map((match) => ({
        kind: "file",
        name: match.path,
        id: match.rootId,
        path: match.path,
        description: rootById.get(match.rootId),
      }));
      return refs as T;
    }

    return [] as T;
  }

  // 16. Admin-only list endpoints (graceful empty array on non-admin)
  if (
    httpMethod === "GET" &&
    (pathname === "/projects" ||
      pathname === "/skills" ||
      pathname === "/agents/archived" ||
      pathname === "/fs/browse")
  ) {
    if (!isAdmin) return [] as T;
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    ).catch(() => [] as T);
  }

  // 16b. Works (tasks, notes, deadlines, triage, settings)
  const isWorksRead =
    httpMethod === "GET" &&
    (pathname.startsWith("/tasks/") ||
      pathname === "/settings/task-reminders" ||
      pathname === "/settings/task-dispatch");
  if (isWorksRead) {
    const emptyForWorks = (): unknown => {
      switch (pathname) {
        case "/tasks/notes/bookmark":
          return { noteId: "" };
        case "/tasks/notes-directory":
          return { path: "", defaultPath: "", custom: false };
        case "/tasks/triage/latest":
          return null;
        case "/settings/task-reminders":
          return { defaultRemindOffsets: [30], allDayReminderTime: "09:00" };
        case "/settings/task-dispatch":
          return {};
        default:
          return [];
      }
    };
    if (!canWorkspace) {
      return emptyForWorks() as T;
    }
    if (!peer.node.online) {
      throw Object.assign(new Error("Target computer is offline"), {
        status: 503,
      });
    }
    return rawRequest<T>(nodeSubPath(peer.nodeId, path), undefined, "GET", signal);
  }

  // 16c. Read-only directory groups for remote Agents / Projects
  if (
    httpMethod === "GET" &&
    /^\/agents\/[^/]+\/working-copies$/.test(pathname)
  ) {
    if (!peer.node.online) return [] as T;
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    ).catch(() => [] as T);
  }
  if (
    httpMethod === "GET" &&
    /^\/projects\/[^/]+\/working-copies$/.test(pathname)
  ) {
    if (!isAdmin || !peer.node.online) return [] as T;
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    ).catch(() => [] as T);
  }

  // 17. Desktop-only / non-peer endpoints with safe empty defaults
  if (
    httpMethod === "GET" &&
    (pathname === "/plugins" ||
      pathname === "/skill-subscriptions" ||
      pathname === "/skills/scope" ||
      pathname === "/references/resources" ||
      pathname === "/remote" ||
      /^\/(agents|projects)\/[^/]+\/(working-copies\/options|worktrees)/.test(
        pathname,
      ) ||
      pathname.startsWith("/channels/feishu/"))
  ) {
    return [] as T;
  }
  if (httpMethod === "GET" && pathname === "/search/messages") {
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    ).catch(() => [] as T);
  }
  if (httpMethod === "GET" && pathname === "/search/conversation") {
    if (!peer.node.online) return [] as T;
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    ).catch(() => [] as T);
  }
  if (
    httpMethod === "GET" &&
    (pathname === "/plugin-update-settings" ||
      pathname === "/skill-update-settings" ||
      pathname === "/settings/questions")
  ) {
    return {} as T;
  }
  if (httpMethod === "GET" && pathname === "/provider-candidates") {
    return null as T;
  }
  if (httpMethod === "DELETE" && /^\/agents\/[^/]+\/terminal$/.test(pathname)) {
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, path),
      body,
      "DELETE",
      signal,
    ).catch((err) => {
      if (
        err &&
        typeof err === "object" &&
        "status" in err &&
        (err.status === 404 || err.status === 405)
      ) {
        return true as T;
      }
      throw err;
    });
  }
  if (httpMethod === "DELETE" && /^\/attachments\/[^/]+$/.test(pathname)) {
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "DELETE",
      signal,
    ).catch((err) => {
      if (
        err &&
        typeof err === "object" &&
        "status" in err &&
        (err.status === 404 || err.status === 405)
      ) {
        return true as T;
      }
      throw err;
    });
  }

  if (httpMethod === "GET" && /^\/agents\/[^/]+\/comparison-info$/.test(pathname)) {
    if (!peer.node.online) {
      return { hasGitRepo: false, dirty: false, hasSetup: false } as T;
    }
    return rawRequest<T>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    ).catch(() => ({ hasGitRepo: false, dirty: false, hasSetup: false }) as T);
  }

  // 18. Default pass-through to /api/nodes/{nodeId}{path}
  return rawRequest<T>(nodeSubPath(peer.nodeId, path), body, httpMethod, signal);
}
