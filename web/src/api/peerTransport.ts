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

let activePeer: PeerNodeConfig | null = null;
let composerMetaCache: {
  nodeId: string;
  key: string;
  data: ComposerMeta;
  at: number;
} | null = null;
let composerMetaInflight = new Map<string, Promise<ComposerMeta | null>>();
let knownAgentIds: string[] = [];
let knownChatAgents = new Map<string, string>();
let cachedRuns = new Map<string, Run>();
let cachedSessions = new Map<string, Session>();

export function setPeerNode(config: PeerNodeConfig | null) {
  const prevId = activePeer?.nodeId ?? null;
  const nextId = config?.nodeId ?? null;
  activePeer = config;
  if (prevId !== nextId) {
    composerMetaCache = null;
    composerMetaInflight.clear();
    knownAgentIds = [];
    knownChatAgents.clear();
    cachedRuns.clear();
    cachedSessions.clear();
  }
}

export function getPeerNode(): PeerNodeConfig | null {
  return activePeer;
}

export function isPeerMode(): boolean {
  return activePeer !== null;
}

export function apiBaseUrl(): string {
  return activePeer
    ? `/api/nodes/${encodeURIComponent(activePeer.nodeId)}`
    : "/api";
}

export function apiUrl(path: string): string {
  if (!activePeer || path.startsWith("/nodes/") || path.startsWith("/spaces/")) {
    return `/api${path}`;
  }
  return `${apiBaseUrl()}${path}`;
}

export interface PeerRealtimeConfig {
  wsPath: string;
  overviewChannel: string;
  worksChannel: string;
  chatChannel: (chatId: string) => string;
  liveChannel: (chatId: string) => string;
}

export function peerRealtimeConfig(): PeerRealtimeConfig {
  if (!activePeer) {
    return {
      wsPath: "/api/realtime",
      overviewChannel: "local:overview",
      worksChannel: "local:works",
      chatChannel: (chatId) => `local:chat:${chatId}`,
      liveChannel: (chatId) => `local:live:${chatId}`,
    };
  }
  const nodeId = activePeer.nodeId;
  return {
    wsPath: activePeer.spaceId
      ? `/api/spaces/${encodeURIComponent(activePeer.spaceId)}/realtime`
      : "/api/realtime",
    overviewChannel: `node:${nodeId}:overview`,
    worksChannel: `node:${nodeId}:works`,
    chatChannel: (chatId) => `node:${nodeId}:chat:${chatId}`,
    liveChannel: (chatId) => `node:${nodeId}:live:${chatId}`,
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

function normalizeRun(run: Run, fallbackItems?: Run["items"]): Run {
  const items = Array.isArray(run.items)
    ? run.items
    : Array.isArray(fallbackItems)
      ? fallbackItems
      : [];
  const attachments = Array.isArray(run.attachments) ? run.attachments : [];
  if (items === run.items && attachments === run.attachments) return run;
  return { ...run, items, attachments };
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

function syncOverviewRunItems(queryClient: QueryClient, runs: Run[]) {
  if (!runs.length) return;
  const byId = new Map(runs.map((r) => [r.id, r]));
  queryClient.setQueryData<Overview>(["overview"], (old) => {
    if (!old?.runs?.length) return old;
    let changed = false;
    const nextRuns = old.runs.map((run) => {
      const fresh = byId.get(run.id);
      if (fresh && fresh.items.length > 0 && run.items.length === 0) {
        changed = true;
        return { ...run, items: fresh.items, attachments: fresh.attachments };
      }
      return run;
    });
    return changed ? { ...old, runs: nextRuns } : old;
  });
}

function mergeOverviewRequests(
  queryClient: QueryClient,
  requests: Request[] | undefined,
) {
  if (!requests?.length) return;
  queryClient.setQueryData<Overview>(["overview"], (old) => {
    if (!old) return old;
    const byId = new Map(old.requests.map((item) => [item.id, item]));
    let changed = false;
    for (const rawReq of requests) {
      const req = normalizeRequest(rawReq);
      const existing = byId.get(req.id);
      if (req.status === "pending") {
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
    return changed ? { ...old, requests: [...byId.values()] } : old;
  });
}

function rememberRunsAndSessions(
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
  if (cachedRuns.size > 1200) {
    const excess = cachedRuns.size - 800;
    let removed = 0;
    for (const key of cachedRuns.keys()) {
      cachedRuns.delete(key);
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
    signal?: AbortSignal;
  },
): Promise<ComposerMeta | null> {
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
  if (
    !options?.force &&
    !refresh &&
    composerMetaCache &&
    composerMetaCache.nodeId === peer.nodeId &&
    (composerMetaCache.key === cacheKey || (!options?.agentId && !provider)) &&
    Date.now() - composerMetaCache.at < COMPOSER_META_TTL_MS
  ) {
    return composerMetaCache.data;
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
      if (activePeer?.nodeId === peer.nodeId) {
        composerMetaCache = {
          nodeId: peer.nodeId,
          key: cacheKey,
          data,
          at: Date.now(),
        };
      }
      return data;
    })
    .catch((err) => {
      if (refresh) throw err;
      return null;
    })
    .finally(() => {
      composerMetaInflight.delete(inflightKey);
    });
  composerMetaInflight.set(inflightKey, promise);
  return promise;
}

function findCachedRootRun(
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

export async function peerApi<T>(
  peer: PeerNodeConfig,
  path: string,
  body: unknown,
  method: string | undefined,
  signal: AbortSignal | undefined,
  rawRequest: RawApiCaller,
  queryClient: QueryClient,
): Promise<T> {
  // Already explicitly node-scoped or hub-scoped (e.g. NodeAgentForm, Hub APIs).
  if (path.startsWith("/nodes/") || path.startsWith("/spaces/")) {
    return rawRequest<T>(path, body, method, signal);
  }

  const httpMethod = method ?? (body === undefined ? "GET" : "POST");
  const parsed = new URL(path, "http://localhost");
  const pathname = parsed.pathname;
  const params = parsed.searchParams;
  const isAdmin = peer.node.accessLevel === "admin";
  const canWorkspace = ["workspace", "admin"].includes(peer.node.accessLevel);
  const canFiles = peer.node.features?.includes("fs_v1") && canWorkspace;

  // 1. Overview
  if (httpMethod === "GET" && pathname === "/overview") {
    const raw = await rawRequest<PeerNodeOverview>(
      nodeSubPath(peer.nodeId, "/overview?progress=1"),
      undefined,
      "GET",
      signal,
    );
    const prevOverview = queryClient.getQueryData<Overview>(["overview"]);
    const prevRunItems = new Map(
      (prevOverview?.runs ?? []).map((r) => [r.id, r.items]),
    );
    const agents = (raw.agents ?? []).map(normalizeAgent);
    const chats = raw.chats ?? [];
    const conversations = raw.conversations ?? [];
    const runs = (raw.runs ?? []).map((r) =>
      normalizeRun(r, prevRunItems.get(r.id) ?? cachedRuns.get(r.id)?.items),
    );
    knownAgentIds = agents.filter((a) => !a.archived).map((a) => a.id);
    if (!knownAgentIds.length) knownAgentIds = agents.map((a) => a.id);
    knownChatAgents = new Map(chats.map((c) => [c.id, c.agentId]));
    rememberRunsAndSessions(runs);

    const requests = (raw.requests ?? [])
      .filter((req) => req.status === "pending")
      .map(normalizeRequest);

    const overview: Overview = {
      cursor: raw.cursor ?? 0,
      agents,
      projects: prevOverview?.projects ?? [],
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
      deviceId: raw.node?.nodeId ?? peer.nodeId,
      deviceName: raw.node?.name ?? peer.node.name,
      platform: "",
    };
    return overview as T;
  }

  // 2. Chat page
  const chatMatch = pathname.match(/^\/chats\/([^/]+)$/);
  if (httpMethod === "GET" && chatMatch) {
    const rawPage = await rawRequest<ChatView>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    );
    const page: ChatView = {
      ...rawPage,
      sessions: (rawPage.sessions ?? []).map(normalizeSession),
      entries: rawPage.entries ?? [],
      runs: (rawPage.runs ?? []).map((r) => normalizeRun(r)),
      requests: (rawPage.requests ?? []).map(normalizeRequest),
      comparisons: rawPage.comparisons ?? [],
    };
    rememberRunsAndSessions(page.runs, page.sessions);
    syncOverviewRunItems(queryClient, page.runs);
    mergeOverviewRequests(queryClient, page.requests);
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
    const topicPreviews = rawPage.topicPreviews
      ? Object.fromEntries(
          Object.entries(rawPage.topicPreviews).map(([sid, list]) => [
            sid,
            (list ?? []).map((r) => normalizeRun(r)),
          ]),
        )
      : undefined;
    const page: AgentTopicsView = {
      ...rawPage,
      chats: rawPage.chats ?? [],
      sessions: (rawPage.sessions ?? []).map(normalizeSession),
      entries: rawPage.entries ?? [],
      runs: (rawPage.runs ?? []).map((r) => normalizeRun(r)),
      topicPreviews,
      requests: (rawPage.requests ?? []).map(normalizeRequest),
    };
    rememberRunsAndSessions(page.runs, page.sessions);
    syncOverviewRunItems(queryClient, page.runs);
    mergeOverviewRequests(queryClient, page.requests);
    return page as T;
  }

  // 3. Session runs page
  const sessionRunsMatch = pathname.match(/^\/sessions\/([^/]+)\/runs$/);
  if (httpMethod === "GET" && sessionRunsMatch) {
    const rawPage = await rawRequest<PeerSessionRunsResponse>(
      nodeSubPath(peer.nodeId, path),
      undefined,
      "GET",
      signal,
    );
    const page: PeerSessionRunsResponse = {
      ...rawPage,
      runs: (rawPage.runs ?? []).map((r) => normalizeRun(r)),
      requests: (rawPage.requests ?? []).map(normalizeRequest),
      session: rawPage.session ? normalizeSession(rawPage.session) : undefined,
      queuedRuns: rawPage.queuedRuns?.map((r) => normalizeRun(r)),
    };
    rememberRunsAndSessions(page.runs, undefined, page.session);
    syncOverviewRunItems(queryClient, page.runs);
    mergeOverviewRequests(queryClient, page.requests);
    return page as T;
  }

  // 4. Session view (synthesized from /sessions/{id}/runs + root run)
  const sessionInfoMatch = pathname.match(/^\/sessions\/([^/]+)$/);
  if (httpMethod === "GET" && sessionInfoMatch) {
    const sessionId = decodeURIComponent(sessionInfoMatch[1]);
    const rawPage = await rawRequest<PeerSessionRunsResponse>(
      nodeSubPath(
        peer.nodeId,
        `/sessions/${encodeURIComponent(sessionId)}/runs?before=0&limit=1&toolOutput=lazy&steps=lazy`,
      ),
      undefined,
      "GET",
      signal,
    );
    const page: PeerSessionRunsResponse = {
      ...rawPage,
      runs: (rawPage.runs ?? []).map((r) => normalizeRun(r)),
      requests: (rawPage.requests ?? []).map(normalizeRequest),
      session: rawPage.session ? normalizeSession(rawPage.session) : undefined,
    };
    rememberRunsAndSessions(page.runs, undefined, page.session);
    syncOverviewRunItems(queryClient, page.runs);
    mergeOverviewRequests(queryClient, page.requests);

    const overview = queryClient.getQueryData<Overview>(["overview"]);
    const conv = overview?.conversations.find((c) => c.id === sessionId);
    const session: Session = page.session ??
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

    let root: Run | undefined;
    if (session.chatId) {
      const chatData = queryClient.getQueryData<InfiniteData<ChatView>>([
        "chat",
        session.chatId,
      ]);
      for (const chatPage of chatData?.pages ?? []) {
        const entry = chatPage.entries.find(
          (e) => e.kind === "topic" && e.sessionId === sessionId,
        );
        if (entry) {
          root =
            chatPage.runs.find((r) => r.id === entry.runId) ??
            cachedRuns.get(entry.runId);
          if (root) break;
        }
      }
    }
    if (!root && !page.nextBefore && page.runs.length > 0) {
      root = page.runs[0];
    }

    let source: TopicSource | undefined;
    if (session.sourceRunId) {
      let src = findCachedRootRun(queryClient, session.chatId, session.sourceRunId);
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
    rememberRunsAndSessions(root ? [root] : [], [session]);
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
    const reqs = (res.requests ?? []).map(normalizeRequest);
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
    rememberRunsAndSessions([normalized]);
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
    const runId = receipt.runId || receipt.id;
    const chatId =
      receipt.chatId || (typeof payload.chatId === "string" ? payload.chatId : "");
    const sessionId =
      receipt.sessionId ||
      (typeof payload.sessionId === "string" ? payload.sessionId : "");
    const normalized: Run = {
      id: runId,
      chatId,
      sessionId,
      agentId: typeof payload.agentId === "string" ? payload.agentId : "",
      status: receipt.status === "queued" ? "queued" : "starting",
      sequence: 0,
      input: typeof payload.text === "string" ? payload.text : "",
      attachments: [],
      handoff: false,
      selection: (payload.selection as Run["selection"]) ?? {
        provider: "",
        model: "",
        effort: "",
        fast: false,
      },
      items: [],
      createdAt: now,
      ...(typeof payload.operation === "string"
        ? { operation: payload.operation }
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
      const reqMatch = pathname.match(/^\/requests\/([^/]+)\/answer$/);
      if (reqMatch) {
        const answeredId = decodeURIComponent(reqMatch[1]);
        queryClient.setQueryData<Overview>(["overview"], (old) =>
          old
            ? {
                ...old,
                requests: old.requests.filter((r) => r.id !== answeredId),
              }
            : old,
        );
      }
      void queryClient.invalidateQueries({ queryKey: ["chat"] });
      void queryClient.invalidateQueries({ queryKey: ["agent-topics"] });
      void queryClient.invalidateQueries({ queryKey: ["session"] });
      void queryClient.invalidateQueries({ queryKey: ["overview"] });
    }
    return res;
  }

  // 8-9. Cleared (also mirrored to Hub space) / Typing
  if (httpMethod === "POST" && pathname === "/sessions/cleared") {
    const items =
      body && typeof body === "object" && "items" in body
        ? (body as { items: unknown[] }).items
        : [];
    if (!items.length) return true as T;
    const tasks: Promise<unknown>[] = [];
    if (peer.node.online) {
      tasks.push(
        rawRequest(
          nodeSubPath(peer.nodeId, "/sessions/cleared"),
          { items },
          "POST",
          signal,
        ),
      );
    }
    if (peer.spaceId) {
      tasks.push(
        rawRequest(
          `/spaces/${encodeURIComponent(peer.spaceId)}/cleared`,
          { deviceId: peer.nodeId, items },
          "POST",
          signal,
        ),
      );
    }
    if (!tasks.length) return true as T;
    const results = await Promise.allSettled(tasks);
    if (results.every((r) => r.status === "rejected")) {
      throw (results[0] as PromiseRejectedResult).reason;
    }
    return true as T;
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
      >(nodeSubPath(peer.nodeId, "/providers"), undefined, "GET", signal).catch(
        () => [],
      );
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
    const meta = await fetchComposerMeta(peer, rawRequest, queryClient, {
      provider: refresh ? providerId : undefined,
      force: refresh,
      refresh,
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
      ).catch((err) => {
        if (refresh) throw err;
        return [] as ModelInfo[];
      });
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

  // 14. Starred models (GET derives from composer meta; PUT passes through to /peer/v1/settings/starred-models)
  if (httpMethod === "GET" && pathname === "/settings/starred-models") {
    const meta = await fetchComposerMeta(peer, rawRequest, queryClient);
    return (meta?.starredModels ?? {}) as T;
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
      const found = await rawRequest<FileSearch>(
        nodeSubPath(
          peer.nodeId,
          `/agents/${encodeURIComponent(agentId)}/files/search?${new URLSearchParams({
            mode: "path",
            query: params.get("query") ?? "",
          })}`,
        ),
        undefined,
        "GET",
        signal,
      ).catch((): FileSearch => ({ matches: [], truncated: false }));
      const refs: Reference[] = (found.matches ?? []).map((match) => ({
        kind: "file",
        name: match.path.split("/").at(-1) || match.path,
        id: match.rootId,
        path: match.path,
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
    if (!canWorkspace || !peer.node.online) {
      return emptyForWorks() as T;
    }
    return rawRequest<T>(nodeSubPath(peer.nodeId, path), undefined, "GET", signal);
  }

  // 17. Desktop-only / non-peer endpoints with safe empty defaults
  if (
    httpMethod === "GET" &&
    (pathname === "/plugins" ||
      pathname === "/skill-subscriptions" ||
      pathname === "/skills/scope" ||
      pathname === "/references/resources" ||
      pathname === "/remote" ||
      /^\/(agents|projects)\/[^/]+\/(working-copies|worktrees)/.test(pathname) ||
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
    return { matches: [] } as T;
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

  // 18. Default pass-through to /api/nodes/{nodeId}{path}
  return rawRequest<T>(nodeSubPath(peer.nodeId, path), body, httpMethod, signal);
}
