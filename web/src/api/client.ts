import {
  focusManager,
  notifyManager,
  QueryClient,
  type InfiniteData,
} from "@tanstack/react-query";
import type {
  AgentTopicsView,
  Automation,
  AutomationRun,
  ChatView,
  ComparisonResult,
  Conversation,
  Event,
  Issue,
  Overview,
  ReadRange,
  Request,
  Run,
  Session,
  SessionRuntime,
  SessionRuns,
  SessionView,
} from "./types.gen";
import {
  applyRunProgress,
  mergeRunSnapshot,
  progressHistory,
  progressRuns,
  resetProgressRevisions,
  syncOverviewRunItems,
} from "./runProgress.ts";
import {
  appendRunToAgentTopicsHistory,
  appendRunToChatHistory,
  appendRunToSessionRuns,
  buildSeedSession,
  ensureSteeredUserItem,
  isLiveOverviewRun,
  markLiveAgentTopicsWrite,
  markLiveChatWrite,
  markLiveRunWrite,
  markLiveSessionWrite,
  patchSteeredTargetInHistory,
  reconcileOverviewSnapshot,
  rememberRunSendKey,
  stripMatchingOptimisticRuns,
} from "./sendCache.ts";
import { subscribeChannel } from "./realtime.ts";
import {
  clearPeerCache,
  invalidatePeerComposerCache,
  invalidatePeerSessionCache,
  peerApi,
  peerApiBaseUrl,
  peerApiUrl,
  peerRealtimeConfig,
  type PeerNodeConfig,
  type PeerRealtimeConfig,
} from "./peerTransport.ts";

export {
  clearPeerCache,
  peerApiBaseUrl,
  peerApiUrl,
  peerRealtimeConfig,
  syncOverviewRunItems,
};
export type { PeerNodeConfig, PeerRealtimeConfig };

type StarredModelsSyncHandler = (client: QueryClient) => void;
let starredModelsSyncHandler: StarredModelsSyncHandler | null = null;
export function setStarredModelsSyncHandler(
  handler: StarredModelsSyncHandler | null,
) {
  starredModelsSyncHandler = handler;
}

// Native windows can regain focus without changing document visibility.
// Queries still opt into refresh through refetchOnWindowFocus.
focusManager.setEventListener((onFocus) => {
  if (typeof window === "undefined") return;
  const refresh = () => onFocus();
  window.addEventListener("focus", refresh);
  document.addEventListener("visibilitychange", refresh);
  return () => {
    window.removeEventListener("focus", refresh);
    document.removeEventListener("visibilitychange", refresh);
  };
});

export const createQueryClient = () => new QueryClient({
  defaultOptions: {
    queries: { retry: 1, staleTime: 10_000, refetchOnWindowFocus: false },
    mutations: { retry: false },
  },
});

// Immutable local desktop QueryClient. Remote hosts own isolated QueryClients
// registered via registerClientPeer(), with zero global mutable active-peer state.
export const localQueryClient = createQueryClient();
export const queryClient = localQueryClient;

const clientPeers = new WeakMap<QueryClient, PeerNodeConfig | null>();
export function registerClientPeer(
  client: QueryClient,
  peer: PeerNodeConfig | null,
) {
  clientPeers.set(client, peer);
}

export function getClientPeer(client: QueryClient): PeerNodeConfig | null {
  return clientPeers.get(client) ?? null;
}

export function clientApiBaseUrl(client: QueryClient): string {
  return peerApiBaseUrl(getClientPeer(client));
}

export function clientApiUrl(client: QueryClient, path: string): string {
  return peerApiUrl(getClientPeer(client), path);
}

export function resetTaskNotes(client: QueryClient = localQueryClient) {
  void client.resetQueries({ queryKey: ["task-notes"] });
  void client.resetQueries({ queryKey: ["task-note"] });
  void client.invalidateQueries({ queryKey: ["task-bookmark-note"] });
  void client.invalidateQueries({ queryKey: ["task-draft-note"] });
  void client.invalidateQueries({ queryKey: ["works-organization"] });
  void client.invalidateQueries({ queryKey: ["issues"] });
}

export class APIError extends Error {
  readonly status: number;
  readonly code?: string;
  constructor(message: string, status: number, code?: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}
type NodeRequest = <T>(
  path: string,
  method: string,
  body?: unknown,
  signal?: AbortSignal,
) => Promise<T>;
type NodeBlobFetcher = (
  path: string,
  signal?: AbortSignal,
) => Promise<{ blob: Blob; contentType: string }>;
type ApiWebSocketFactory = (
  url: string,
  protocols?: string | string[],
) => WebSocket;

let requestOnDevice: NodeRequest | undefined;
let fetchBlobOnDevice: NodeBlobFetcher | undefined;
let apiWebSocketFactory: ApiWebSocketFactory | undefined;
const blobFetcherChangeListeners = new Set<() => void>();

export function bindMobileNodeRequests(request: NodeRequest | undefined) {
  requestOnDevice = request;
}

export function bindNodeBlobFetcher(fetcher: NodeBlobFetcher | undefined) {
  if (fetchBlobOnDevice === fetcher) return;
  fetchBlobOnDevice = fetcher;
  for (const listener of blobFetcherChangeListeners) {
    listener();
  }
}

export function onNodeBlobFetcherChange(listener: () => void): () => void {
  blobFetcherChangeListeners.add(listener);
  return () => {
    blobFetcherChangeListeners.delete(listener);
  };
}

export function hasNodeBlobFetcher(): boolean {
  return fetchBlobOnDevice !== undefined;
}

export async function fetchApiBlob(
  url: string,
  signal?: AbortSignal,
): Promise<{ blob: Blob; contentType: string }> {
  if (fetchBlobOnDevice && url.startsWith("/api/nodes/")) {
    return fetchBlobOnDevice(url, signal);
  }
  const response = await fetch(url, { signal, credentials: "same-origin" });
  if (!response.ok) {
    throw new APIError(await response.text(), response.status);
  }
  const blob = await response.blob();
  return {
    blob,
    contentType: response.headers.get("content-type") || blob.type || "application/octet-stream",
  };
}

export function setApiWebSocketFactory(factory: ApiWebSocketFactory | undefined) {
  apiWebSocketFactory = factory;
}

export function hasApiWebSocketFactory(): boolean {
  return apiWebSocketFactory !== undefined;
}

export function createApiWebSocket(
  url: string | URL,
  protocols?: string | string[],
): WebSocket {
  const raw = typeof url === "string" ? url : url.toString();
  if (apiWebSocketFactory) {
    return apiWebSocketFactory(raw, protocols);
  }
  return protocols !== undefined
    ? new WebSocket(raw, protocols)
    : new WebSocket(raw);
}

export function resolveHttpMethod(
  body: unknown,
  method?: string,
): string {
  return method ?? (body === undefined ? "GET" : "POST");
}

async function rawApi<T>(
  path: string,
  body?: unknown,
  method?: string,
  signal?: AbortSignal,
): Promise<T> {
  const resolvedMethod = resolveHttpMethod(body, method);
  if (requestOnDevice && path.startsWith("/nodes/")) {
    return requestOnDevice<T>("/api" + path, resolvedMethod, body, signal);
  }
  let headers: Record<string, string> | undefined;
  if (typeof document !== "undefined") {
    headers = {
      "X-Lever-Surface": document.documentElement.dataset.desktopPlatform
        ? "desktop"
        : "web",
    };
  }
  const init: RequestInit = {
    method: resolvedMethod,
    signal,
    credentials: "same-origin",
  };
  if (body !== undefined) {
    if (body instanceof FormData) {
      init.body = body;
    } else if (
      body instanceof Blob ||
      body instanceof Uint8Array ||
      body instanceof ArrayBuffer
    ) {
      headers = { ...headers, "Content-Type": "application/octet-stream" };
      init.body =
        body instanceof Uint8Array
          ? new Blob([body as Uint8Array<ArrayBuffer>])
          : body;
    } else {
      headers = { ...headers, "Content-Type": "application/json" };
      init.body = JSON.stringify(body);
    }
  }
  if (headers) {
    init.headers = headers;
  }
  const response = await fetch(`/api${path}`, init);
  if (!response.ok) {
    const text = await response.text();
    let message = text;
    let code: string | undefined;
    try {
      const failure = JSON.parse(text);
      message = failure.error ?? text;
      if (typeof failure.code === "string") code = failure.code;
    } catch {
      /* Plain HTTP errors are already readable. */
    }
    throw new APIError(message, response.status, code);
  }
  if (
    response.headers.get("X-Lever-Dropbox-Queued") === "1" ||
    response.status === 202
  ) {
    const cleanPath = path.split("?")[0] ?? path;
    const isCursorRoute =
      cleanPath === "/sessions/read" ||
      cleanPath === "/sessions/cleared" ||
      cleanPath.endsWith("/sessions/read") ||
      cleanPath.endsWith("/sessions/cleared");
    if (!isCursorRoute) {
      throw new APIError("Remote host is offline", 503, "host_offline");
    }
  }
  return response.json();
}

export async function localApi<T>(
  path: string,
  body?: unknown,
  method?: string,
  signal?: AbortSignal,
): Promise<T> {
  return rawApi<T>(path, body, method, signal);
}

export async function clientApi<T>(
  client: QueryClient,
  path: string,
  body?: unknown,
  method?: string,
  signal?: AbortSignal,
): Promise<T> {
  const peer = getClientPeer(client);
  if (peer) {
    return peerApi<T>(peer, path, body, method, signal, rawApi, client);
  }
  return rawApi<T>(path, body, method, signal);
}

export async function api<T>(
  path: string,
  body?: unknown,
  method?: string,
  signal?: AbortSignal,
): Promise<T> {
  return rawApi<T>(path, body, method, signal);
}

export function apiUrl(path: string): string {
  return `/api${path}`;
}

export async function pair() {
  const token = new URLSearchParams(location.hash.slice(1)).get("token");
  if (token) {
    await api("/pair", { token });
    history.replaceState(null, "", location.pathname + location.search);
  }
}

export const active = (status: string) =>
  ["starting", "running", "waiting_user", "cancelling", "unknown"].includes(
    status,
  );

export function updateHistoryRun<Page extends { runs: Run[] }>(
  history: InfiniteData<Page> | undefined,
  run: Run,
): InfiniteData<Page> | undefined {
  if (!history) return;
  let changed = false;
  const pages = history.pages.map((page) => {
    const index = page.runs.findIndex((item) => item.id === run.id);
    if (index < 0) return page;
    const merged = mergeRunSnapshot(run, page.runs[index]);
    if (merged === page.runs[index]) return page;
    changed = true;
    const runs = page.runs.slice();
    runs[index] = merged;
    return { ...page, runs };
  });
  // An event outside the loaded pages must not mark invalidated history fresh.
  return changed ? { ...history, pages } : undefined;
}

export function updateHistoryRequest<
  Page extends { runs: Run[]; requests?: Request[] },
>(
  history: InfiniteData<Page> | undefined,
  request: Request,
): InfiniteData<Page> | undefined {
  if (!history) return;
  let changed = false;
  const pages = history.pages.map((page) => {
    const existing = page.requests ?? [];
    const index = existing.findIndex((item) => item.id === request.id);
    const hasRun = page.runs.some((run) => run.id === request.runId);
    if (index < 0 && !hasRun) return page;
    changed = true;
    const requests = existing.slice();
    if (index >= 0) requests[index] = request;
    else requests.push(request);
    return { ...page, requests };
  });
  return changed ? { ...history, pages } : undefined;
}

function normalizeSessionRuntime(
  runtime: SessionRuntime | undefined,
): SessionRuntime | undefined {
  if (!runtime) return undefined;
  if (
    runtime.goal === undefined &&
    runtime.context === undefined &&
    runtime.commands === undefined &&
    !runtime.promptedAt &&
    !runtime.memoryInjected
  ) {
    return undefined;
  }
  return runtime;
}

export function updateHistorySessionRuntime<
  Page extends { sessions: Session[] },
>(
  history: InfiniteData<Page> | undefined,
  sessionId: string,
  runtime: SessionRuntime | undefined,
): InfiniteData<Page> | undefined {
  if (!history || !sessionId) return;
  let changed = false;
  const pages = history.pages.map((page) => {
    const index = page.sessions.findIndex((item) => item.id === sessionId);
    if (index < 0) return page;
    changed = true;
    const sessions = page.sessions.slice();
    sessions[index] = { ...sessions[index], runtime };
    return { ...page, sessions };
  });
  return changed ? { ...history, pages } : undefined;
}

// In-place history patches do not advance page.cursor, so preserve query
// freshness and invalidation state until a real snapshot refetch completes.
function patchHistoryQueries<T>(
  queryClient: QueryClient,
  queryKey: readonly unknown[],
  updater: (old: T | undefined) => T | undefined,
) {
  for (const query of queryClient.getQueryCache().findAll({ queryKey })) {
    const prev = query.state.data as T | undefined;
    const next = updater(prev);
    if (next === undefined || next === prev) continue;
    const wasInvalidated = query.state.isInvalidated;
    const updatedAt = query.state.dataUpdatedAt;
    queryClient.setQueryData<T>(
      query.queryKey,
      next,
      updatedAt > 0 ? { updatedAt } : undefined,
    );
    if (wasInvalidated) {
      query.setState({ isInvalidated: true });
    }
  }
}

function hasStaleCachedCursor(
  queryClient: QueryClient,
  queryKey: readonly unknown[],
  unreadSequence: number,
) {
  if (unreadSequence <= 0) return false;
  return queryClient
    .getQueryCache()
    .findAll({ queryKey })
    .some((query) => {
      if (query.state.isInvalidated || query.state.fetchStatus === "fetching") {
        return false;
      }
      const data = query.state.data as
        | InfiniteData<{ cursor?: number }>
        | undefined;
      const cursor = data?.pages[0]?.cursor;
      return typeof cursor === "number" && cursor < unreadSequence;
    });
}

export async function fetchLocalOverview(context?: { signal?: AbortSignal; client?: QueryClient }) {
  const client = context?.client ?? localQueryClient;
  const requestedAt = Date.now();
  const raw = await clientApi<Overview>(
    client,
    "/overview?scope=local&toolOutput=lazy",
    undefined,
    "GET",
    context?.signal,
  );
  const existing = client.getQueryData<Overview>(["overview"]);
  return reconcileOverviewSnapshot(existing, raw, requestedAt);
}

function sameReadRanges(
  a: readonly ReadRange[] | undefined,
  b: readonly ReadRange[] | undefined,
): boolean {
  if (a === b) return true;
  if (!a?.length && !b?.length) return true;
  if (!a || !b || a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i].after !== b[i].after || a[i].through !== b[i].through) {
      return false;
    }
  }
  return true;
}

function sameJsonValue<T>(a: T | undefined, b: T | undefined): boolean {
  if (a === b) return true;
  if (a === undefined && b === undefined) return true;
  return JSON.stringify(a ?? null) === JSON.stringify(b ?? null);
}

function sameConversation(a: Conversation, b: Conversation) {
  return (
    a.id === b.id &&
    a.nodeId === b.nodeId &&
    a.chatId === b.chatId &&
    a.agentId === b.agentId &&
    a.kind === b.kind &&
    a.title === b.title &&
    a.preview === b.preview &&
    a.createdAt === b.createdAt &&
    a.messageAt === b.messageAt &&
    a.finishedAt === b.finishedAt &&
    a.unreadSequence === b.unreadSequence &&
    a.readSequence === b.readSequence &&
    a.readAt === b.readAt &&
    a.manualUnreadSequence === b.manualUnreadSequence &&
    sameReadRanges(a.readAhead, b.readAhead) &&
    sameReadRanges(a.keptReports, b.keptReports) &&
    a.clearedSequence === b.clearedSequence &&
    a.clearedAt === b.clearedAt &&
    a.pinnedAt === b.pinnedAt &&
    Boolean(a.backgroundOnly) === Boolean(b.backgroundOnly) &&
    a.workingCopyId === b.workingCopyId &&
    a.workingCopyName === b.workingCopyName &&
    a.comparison?.id === b.comparison?.id &&
    a.taskId === b.taskId &&
    a.source === b.source &&
    a.automationId === b.automationId &&
    sameJsonValue(a.evidences, b.evidences) &&
    sameJsonValue(a.prBinding, b.prBinding) &&
    sameJsonValue(a.delegationSender, b.delegationSender)
  );
}

function withAdvancedOverviewCursor(
  overview: Overview,
  sequence: number | undefined,
): Overview {
  if (!sequence || sequence <= (overview.cursor ?? 0)) return overview;
  return { ...overview, cursor: sequence };
}

function advanceOverviewCursorInCache(
  queryClient: QueryClient,
  sequence: number | undefined,
) {
  if (!sequence || sequence <= 0) return;
  const overviewQuery = queryClient
    .getQueryCache()
    .find({ queryKey: ["overview"] });
  const prev = overviewQuery?.state.data as Overview | undefined;
  if (!prev || (prev.cursor ?? 0) >= sequence) return;
  const wasInvalidated = overviewQuery!.state.isInvalidated;
  const updatedAt = overviewQuery!.state.dataUpdatedAt;
  queryClient.setQueryData<Overview>(
    ["overview"],
    (old) => (old ? withAdvancedOverviewCursor(old, sequence) : old),
    updatedAt > 0 ? { updatedAt } : undefined,
  );
  if (wasInvalidated) {
    overviewQuery!.setState({ isInvalidated: true });
  }
}

export function connectEvents(
  _after: number,
  onEvent?: (event: Event) => void,
  device = { client: localQueryClient, peer: getClientPeer(localQueryClient) },
) {
  const { client: queryClient, peer } = device;
  const rt = peerRealtimeConfig(peer);

  let applyingProgress = false;
  const applyProgressImmediate = (events: Iterable<Event>) => {
    applyingProgress = true;
    try {
      notifyManager.batch(() => {
        for (const event of events) {
          const prevOverviewQuery = queryClient
            .getQueryCache()
            .find({ queryKey: ["overview"] });
          const overviewWasInvalidated =
            prevOverviewQuery?.state.isInvalidated ?? false;
          const overviewUpdatedAt = prevOverviewQuery?.state.dataUpdatedAt ?? 0;
          queryClient.setQueryData<Overview>(
            ["overview"],
            (old) => {
              const runs = old && progressRuns(old.runs, event);
              return old && runs ? { ...old, runs } : undefined;
            },
            overviewUpdatedAt > 0 ? { updatedAt: overviewUpdatedAt } : undefined,
          );
          if (overviewWasInvalidated && prevOverviewQuery) {
            prevOverviewQuery.setState({ isInvalidated: true });
          }
          patchHistoryQueries<InfiniteData<ChatView>>(
            queryClient,
            ["chat", event.chatId],
            (old) => progressHistory(old, event),
          );
          patchHistoryQueries<InfiniteData<SessionRuns>>(
            queryClient,
            ["session", event.sessionId, "runs"],
            (old) => progressHistory(old, event),
          );
          queryClient.setQueryData<Run>(["run", event.runId], (old) => {
            const next = old && applyRunProgress(old, event);
            return next !== old ? next : undefined;
          });
          queryClient.setQueriesData<ComparisonResult[]>(
            {
              queryKey: ["comparison"],
              type: "active",
              predicate: (query) => query.queryKey.length === 2,
            },
            (old) => {
              const index =
                old?.findIndex((item) => item.run.id === event.runId) ?? -1;
              if (!old || index < 0) return;
              const run = applyRunProgress(old[index].run, event);
              if (run === old[index].run) return;
              const results = old.slice();
              results[index] = { ...results[index], run };
              return results;
            },
          );
        }
      });
    } finally {
      applyingProgress = false;
    }
  };

  // Coalesce bursty run-progress frames to one latest-wins React Query batch
  // per animation frame in browsers, keeping synchronous semantics in Node tests.
  const pendingProgress = new Map<string, Event>();
  let progressFrame: number | undefined;
  const flushProgress = (runId?: string) => {
    if (pendingProgress.size === 0) return;
    if (runId) {
      const matched: Event[] = [];
      for (const [key, ev] of pendingProgress) {
        if (ev.runId === runId) {
          matched.push(ev);
          pendingProgress.delete(key);
        }
      }
      if (pendingProgress.size === 0 && progressFrame !== undefined) {
        cancelAnimationFrame(progressFrame);
        progressFrame = undefined;
      }
      if (matched.length > 0) applyProgressImmediate(matched);
      return;
    }
    if (progressFrame !== undefined) {
      cancelAnimationFrame(progressFrame);
      progressFrame = undefined;
    }
    const batch = Array.from(pendingProgress.values());
    pendingProgress.clear();
    applyProgressImmediate(batch);
  };
  const applyProgress = (event: Event) => {
    if (typeof requestAnimationFrame !== "function") {
      applyProgressImmediate([event]);
      return;
    }
    const key = `${event.nodeId ?? ""}:${event.runId ?? ""}:${event.progress?.id ?? ""}`;
    const pendingRev = pendingProgress.get(key)?.progress?.rev ?? 0;
    if (pendingRev > (event.progress?.rev ?? 0)) return;
    pendingProgress.set(key, event);
    if (progressFrame === undefined) {
      progressFrame = requestAnimationFrame(() => {
        progressFrame = undefined;
        flushProgress();
      });
    }
  };

  // Coalesce overview refetches with leading+trailing throttling and
  // cancelRefetch: false so bursts of background events never pile up
  // overlapping full /api/overview SQLite dumps.
  const overviewRefetchThrottleMs = 250;
  let lastOverviewRefetchAt = 0;
  let overviewRefetchTimer: ReturnType<typeof setTimeout> | undefined;
  let overviewRefetchInFlight = false;
  let overviewRefetchQueued = false;
  let overviewDirty = false;
  let closed = false;

  const scheduleOverviewRefetch = () => {
    if (closed) return;
    if (overviewRefetchInFlight) {
      overviewRefetchQueued = true;
      return;
    }
    if (overviewRefetchTimer !== undefined) return;
    const elapsed = Date.now() - lastOverviewRefetchAt;
    if (lastOverviewRefetchAt === 0 || elapsed >= overviewRefetchThrottleMs) {
      flushOverviewRefetch();
      return;
    }
    overviewRefetchTimer = setTimeout(
      flushOverviewRefetch,
      overviewRefetchThrottleMs - elapsed,
    );
  };

  const flushOverviewRefetch = () => {
    overviewRefetchTimer = undefined;
    if (closed) return;
    if (overviewRefetchInFlight) {
      overviewRefetchQueued = true;
      return;
    }
    const query = queryClient.getQueryCache().find({ queryKey: ["overview"] });
    if (
      !query ||
      query.getObserversCount() === 0 ||
      (!overviewDirty && !query.state.isInvalidated)
    ) {
      return;
    }
    const elapsed = Date.now() - lastOverviewRefetchAt;
    if (lastOverviewRefetchAt > 0 && elapsed < overviewRefetchThrottleMs) {
      overviewRefetchTimer = setTimeout(
        flushOverviewRefetch,
        overviewRefetchThrottleMs - elapsed,
      );
      return;
    }
    overviewRefetchInFlight = true;
    overviewRefetchQueued = false;
    overviewDirty = false;
    lastOverviewRefetchAt = Date.now();
    void queryClient
      .refetchQueries(
        { queryKey: ["overview"], type: "active" },
        { cancelRefetch: false },
      )
      .finally(() => {
        overviewRefetchInFlight = false;
        if ((overviewRefetchQueued || overviewDirty) && !closed) {
          overviewRefetchQueued = false;
          scheduleOverviewRefetch();
        }
      });
  };

  const invalidateOverview = (immediate = false) => {
    overviewDirty = true;
    void queryClient.invalidateQueries({
      queryKey: ["overview"],
      refetchType: "none",
    });
    if (immediate) {
      // Allow a brief trailing coalesce window (120ms) when multiple runs or
      // subagents complete back-to-back instead of aborting/re-firing full
      // /api/overview snapshots repeatedly.
      const now = Date.now();
      if (now - lastOverviewRefetchAt >= 120) {
        if (overviewRefetchTimer !== undefined) {
          clearTimeout(overviewRefetchTimer);
          overviewRefetchTimer = undefined;
        }
        lastOverviewRefetchAt = 0;
      }
    }
    scheduleOverviewRefetch();
  };

  // Deduplicate persisted events received across overview, works, and active
  // chat channels using exact (nodeId, epoch, sequence) keys so an out-of-order
  // lower-sequence signal from a sibling channel (e.g. conversation-read,
  // conversation-title, session-evidences, session-pr, issues, automations,
  // task-note) is never dropped by a higher-sequence full run/request event.
  // Keep signal-only dedup separate so a signal arriving before its full chat
  // event never blocks the full payload, while duplicate signal deliveries
  // (e.g. works events emitted on both overview and works channels) run once.
  const seenEpochs = new Map<string, string>();
  const seenFullKeys = new Set<string>();
  const seenSignalKeys = new Set<string>();
  const rememberBounded = (set: Set<string>, key: string) => {
    if (set.has(key)) return false;
    if (set.size >= 512) {
      const oldest = set.keys().next().value;
      if (oldest !== undefined) set.delete(oldest);
    }
    set.add(key);
    return true;
  };
  const clearKeysForNode = (set: Set<string>, nodePrefix: string) => {
    for (const key of set) {
      if (key.startsWith(nodePrefix)) set.delete(key);
    }
  };
  const resetHostProgress = () => {
    resetProgressRevisions(peer?.nodeId ?? "");
  };
  const handleEvent = (event: Event) => {
    if (!event || typeof event !== "object") return;
    if (event.type === "run-progress") {
      applyProgress(peer ? { ...event, nodeId: peer.nodeId } : event);
      return;
    }
    if (event.type === "reset") {
      seenEpochs.clear();
      seenFullKeys.clear();
      seenSignalKeys.clear();
      pendingProgress.clear();
      resetHostProgress();
      invalidatePeerSessionCache(queryClient);
      invalidatePeerComposerCache(queryClient);
      if (progressFrame !== undefined) {
        cancelAnimationFrame(progressFrame);
        progressFrame = undefined;
      }
      notifyManager.batch(() => {
        void queryClient.invalidateQueries();
      });
      return;
    }
    if (event.sequence > 0) {
      const nodeKey = event.nodeId || "";
      const epoch = event.epoch || "";
      const prevEpoch = seenEpochs.get(nodeKey);
      if (epoch) {
        if (prevEpoch && prevEpoch !== epoch) {
          const nodePrefix = `${nodeKey}:`;
          clearKeysForNode(seenFullKeys, nodePrefix);
          clearKeysForNode(seenSignalKeys, nodePrefix);
          resetHostProgress();
        }
        seenEpochs.set(nodeKey, epoch);
      }
      const effectiveEpoch = epoch || prevEpoch || "";
      const seqKey = `${nodeKey}:${effectiveEpoch}:${event.sequence}`;
      if (!event.run && !event.request) {
        if (seenFullKeys.has(seqKey)) return;
        if (!rememberBounded(seenSignalKeys, seqKey)) return;
      } else {
        rememberBounded(seenFullKeys, seqKey);
      }
    }
    if (event.type === "run" && event.run) {
      flushProgress(event.run.id);
    }
    notifyManager.batch(() => {
      onEvent?.(event);
      let refreshedHistory = false;
    if (["issues", "automation-runs"].includes(event.type))
      void queryClient.invalidateQueries({ queryKey: ["board-references"] });
    if (event.type === "node-overview") {
      void queryClient.invalidateQueries({ queryKey: ["remote", "nodes"] });
      void queryClient.invalidateQueries({ queryKey: ["nodes"] });
      if (peer) {
        const prevOverview = queryClient.getQueryData<Overview>(["overview"]);
        const sameEpoch =
          !event.epoch ||
          !prevOverview?.syncCursor?.epoch ||
          prevOverview.syncCursor.epoch === event.epoch;
        const alreadyUpToDate =
          Boolean(prevOverview) &&
          sameEpoch &&
          event.sequence !== undefined &&
          event.sequence > 0 &&
          (prevOverview!.syncCursor?.sequence ?? prevOverview!.cursor ?? 0) >=
            event.sequence;
        if (!alreadyUpToDate) {
          invalidateOverview();
        }
        advanceOverviewCursorInCache(queryClient, event.sequence);
      }
      return;
    }
    if (event.type === "starred-models") {
      invalidatePeerComposerCache(queryClient);
      void queryClient.invalidateQueries({ queryKey: ["starred-models"] });
      starredModelsSyncHandler?.(queryClient);
      advanceOverviewCursorInCache(queryClient, event.sequence);
      return;
    }
    if (event.type === "agent-skills") {
      invalidatePeerComposerCache(queryClient);
      void queryClient.invalidateQueries({ queryKey: ["skills"] });
      void queryClient.invalidateQueries({ queryKey: ["agent-skills"] });
      advanceOverviewCursorInCache(queryClient, event.sequence);
      return;
    }
    if (event.type === "auto-retry-settings") {
      void queryClient.invalidateQueries({ queryKey: ["auto-retry-settings"] });
      invalidateOverview();
      advanceOverviewCursorInCache(queryClient, event.sequence);
      return;
    }
    if (event.type === "session-runtime") {
      if (event.sessionId && event.runtime !== undefined) {
        const nextRuntime = normalizeSessionRuntime(event.runtime);
        patchHistoryQueries<SessionView>(
          queryClient,
          ["session", event.sessionId, "info"],
          (old) =>
            old
              ? { ...old, session: { ...old.session, runtime: nextRuntime } }
              : undefined,
        );
        if (event.chatId) {
          patchHistoryQueries<InfiniteData<ChatView>>(
            queryClient,
            ["chat", event.chatId],
            (old) =>
              updateHistorySessionRuntime(old, event.sessionId!, nextRuntime),
          );
        }
        patchHistoryQueries<InfiniteData<AgentTopicsView>>(
          queryClient,
          event.agentId ? ["agent-topics", event.agentId] : ["agent-topics"],
          (old) =>
            updateHistorySessionRuntime(old, event.sessionId!, nextRuntime),
        );
        advanceOverviewCursorInCache(queryClient, event.sequence);
        return;
      }
      // Fallback for legacy Hosts that omit inline event.runtime.
      if (event.sessionId) {
        void queryClient.invalidateQueries({
          queryKey: ["session", event.sessionId, "info"],
        });
      }
      if (event.chatId) {
        void queryClient.invalidateQueries({ queryKey: ["chat", event.chatId] });
      }
      if (event.agentId) {
        void queryClient.invalidateQueries({
          queryKey: ["agent-topics", event.agentId],
        });
      }
      advanceOverviewCursorInCache(queryClient, event.sequence);
      return;
    }
    if (event.type === "session-context-reset") {
      invalidatePeerSessionCache(queryClient, event.sessionId);
      if (event.chatId) {
        void queryClient.invalidateQueries({ queryKey: ["chat", event.chatId] });
      }
      void queryClient.invalidateQueries({
        queryKey: event.agentId
          ? ["agent-topics", event.agentId]
          : ["agent-topics"],
      });
      if (event.sessionId) {
        void queryClient.invalidateQueries({
          queryKey: ["session", event.sessionId, "info"],
        });
      }
      advanceOverviewCursorInCache(queryClient, event.sequence);
      return;
    }
    if (
      event.type === "conversation-title" ||
      event.type === "session-evidences" ||
      event.type === "session-pr"
    ) {
      invalidatePeerSessionCache(queryClient, event.sessionId);
      invalidateOverview();
      if (event.type === "conversation-title") {
        void queryClient.invalidateQueries({ queryKey: ["working-copies"] });
      }
      if (event.chatId)
        void queryClient.invalidateQueries({ queryKey: ["chat", event.chatId] });
      void queryClient.invalidateQueries({
        queryKey: event.agentId
          ? ["agent-topics", event.agentId]
          : ["agent-topics"],
      });
      if (event.sessionId) {
        void queryClient.invalidateQueries({
          queryKey: ["session", event.sessionId],
        });
        if (event.type === "session-pr") {
          void queryClient.invalidateQueries({
            queryKey: ["session-pr", event.sessionId],
          });
        }
      }
      advanceOverviewCursorInCache(queryClient, event.sequence);
      return;
    }
    if (event.type === "comparison" || event.type === "topic-created") {
      if (event.chatId)
        void queryClient.invalidateQueries({
          queryKey: ["chat", event.chatId],
        });
      void queryClient.invalidateQueries({
        queryKey: event.agentId
          ? ["agent-topics", event.agentId]
          : ["agent-topics"],
      });
      invalidateOverview();
      return;
    }
    if (event.type === "conversation-read") {
      const state = queryClient.getQueryState<Overview>(["overview"]);
      const sequence = event.readSequence ?? 0;
      const manualUnreadSequence = event.manualUnreadSequence ?? 0;
      const readAt = event.readAt;
      const conversation = state?.data?.conversations.find(
        (item) =>
          item.id === event.sessionId &&
          (!event.nodeId || event.nodeId === item.nodeId),
      );
      const changed =
        !!conversation &&
        ((conversation.readSequence ?? 0) < sequence ||
          (conversation.manualUnreadSequence ?? 0) !== manualUnreadSequence ||
          (readAt !== undefined && readAt > (conversation.readAt ?? 0)));
      if (
        !state ||
        !conversation ||
        event.readAheadChanged ||
        (changed && (state.fetchStatus !== "idle" || state.isInvalidated))
      ) {
        invalidateOverview();
      } else if (changed) {
        queryClient.setQueryData<Overview>(
          ["overview"],
          (old) =>
            old && {
              ...withAdvancedOverviewCursor(old, event.sequence),
              conversations: old.conversations.map((item) =>
                item === conversation
                  ? {
                      ...item,
                      readSequence: Math.max(item.readSequence ?? 0, sequence),
                      manualUnreadSequence:
                        manualUnreadSequence > 0
                          ? manualUnreadSequence
                          : undefined,
                      readAt:
                        readAt !== undefined && readAt > 0
                          ? Math.max(item.readAt ?? 0, readAt)
                          : item.readAt,
                    }
                  : item,
              ),
            },
          { updatedAt: state.dataUpdatedAt },
        );
      } else {
        advanceOverviewCursorInCache(queryClient, event.sequence);
      }
      return;
    }
    if (event.type === "conversation-cleared") {
      const state = queryClient.getQueryState<Overview>(["overview"]);
      const clearedSeq = event.clearedSequence ?? 0;
      const conversation = event.sessionId
        ? state?.data?.conversations.find(
            (item) =>
              item.id === event.sessionId &&
              (!event.nodeId || event.nodeId === item.nodeId),
          )
        : undefined;
      if (
        conversation &&
        state?.fetchStatus === "idle" &&
        !state.isInvalidated &&
        ((conversation.clearedSequence ?? 0) !== clearedSeq ||
          conversation.clearedAt !== event.clearedAt)
      ) {
        queryClient.setQueryData<Overview>(
          ["overview"],
          (old) =>
            old && {
              ...withAdvancedOverviewCursor(old, event.sequence),
              conversations: old.conversations.map((item) =>
                item === conversation
                  ? {
                      ...item,
                      clearedSequence: clearedSeq,
                      clearedAt: event.clearedAt,
                      readSequence:
                        clearedSeq > 0
                          ? Math.max(
                              item.readSequence ?? 0,
                              item.unreadSequence,
                            )
                          : item.readSequence,
                    }
                  : item,
              ),
            },
          { updatedAt: state.dataUpdatedAt },
        );
      } else {
        advanceOverviewCursorInCache(queryClient, event.sequence);
      }
      invalidateOverview();
      return;
    }
    if (event.type === "channel-delivery") {
      void queryClient.invalidateQueries({ queryKey: ["chat", event.chatId] });
      void queryClient.invalidateQueries({
        queryKey: event.agentId
          ? ["agent-topics", event.agentId]
          : ["agent-topics"],
      });
      if (event.sessionId)
        void queryClient.invalidateQueries({
          queryKey: ["session", event.sessionId],
        });
      return;
    }
    if (event.type === "delegations") {
      const queryKey = ["delegations", event.chatId];
      void queryClient.cancelQueries({ queryKey });
      void queryClient.invalidateQueries({ queryKey });
      void queryClient.invalidateQueries({
        queryKey: event.agentId
          ? ["agent-topics", event.agentId]
          : ["agent-topics"],
      });
      return;
    }
    if (event.type === "delegation-settings") {
      void queryClient.invalidateQueries({ queryKey: ["delegation-settings"] });
      invalidateOverview();
      return;
    }
    if (event.type === "permission-settings") {
      invalidatePeerComposerCache(queryClient);
      void queryClient.invalidateQueries({ queryKey: ["permission-settings"] });
      invalidateOverview();
      void queryClient.invalidateQueries({ queryKey: ["models"] });
      return;
    }
    if (event.type === "question-settings") {
      void queryClient.invalidateQueries({ queryKey: ["question-settings"] });
      invalidateOverview();
      return;
    }
    if (event.type === "guardrail-settings") {
      void queryClient.invalidateQueries({ queryKey: ["guardrail-settings"] });
      invalidateOverview();
      return;
    }
    if (event.type === "keep-awake-settings") {
      void queryClient.invalidateQueries({ queryKey: ["keep-awake-settings"] });
      invalidateOverview();
      return;
    }
    if (event.type === "terminal-settings") {
      void queryClient.invalidateQueries({ queryKey: ["terminal-settings"] });
      return;
    }
    if (event.type === "change-actions-settings") {
      void queryClient.invalidateQueries({
        queryKey: ["change-actions-settings"],
      });
      invalidateOverview();
      return;
    }
    if (event.type === "task-views") {
      void queryClient.invalidateQueries({ queryKey: ["task-views"] });
      return;
    }
    if (event.type === "task-triage") {
      void queryClient.invalidateQueries({ queryKey: ["task-triage-latest"] });
      return;
    }
    if (event.type === "task-reminder") {
      void queryClient.invalidateQueries({ queryKey: ["issues"] });
      return;
    }
    if (event.type === "script-decision") {
      void queryClient.invalidateQueries({ queryKey: ["script-decisions"] });
      return;
    }
    if (event.type === "pr-alert") {
      void queryClient.invalidateQueries({ queryKey: ["pr-alerts"] });
      if (event.sessionId) {
        void queryClient.invalidateQueries({
          queryKey: ["session-pr", event.sessionId],
        });
      }
      return;
    }
    if (event.type === "script-notification") {
      if (event.sessionId) {
        void queryClient.invalidateQueries({
          queryKey: ["attention-decision-context", event.sessionId],
        });
        void queryClient.invalidateQueries({
          queryKey: ["session", event.sessionId],
        });
      }
      if (event.chatId) {
        void queryClient.invalidateQueries({
          queryKey: ["chat", event.chatId],
        });
      }
      void queryClient.invalidateQueries({ queryKey: ["automation-runs"] });
      return;
    }
    if (event.type === "task-reminder-settings") {
      void queryClient.invalidateQueries({
        queryKey: ["task-reminder-settings"],
      });
      return;
    }
    if (event.type === "task-dispatch-settings") {
      void queryClient.invalidateQueries({
        queryKey: ["task-dispatch-settings"],
      });
      return;
    }
    if (event.type === "task-sources") {
      void queryClient.invalidateQueries({ queryKey: ["task-sources"] });
      return;
    }
    if (event.type === "automations" || event.type === "automation-runs") {
      void queryClient.invalidateQueries({ queryKey: ["automations"] });
      void queryClient.invalidateQueries({ queryKey: ["automation-snapshot"] });
      if (event.type === "automation-runs") {
        void queryClient.invalidateQueries({ queryKey: ["automation-runs"] });
        void queryClient.invalidateQueries({ queryKey: ["issues"] });
        void queryClient.invalidateQueries({
          queryKey: ["attention-decision-context"],
        });
      }
      return;
    }
    if (event.type === "note-handover") {
      void queryClient.invalidateQueries({
        queryKey: ["note-handover", event.taskNoteId],
      });
      return;
    }
    if (event.type === "task-bookmark-note") {
      void queryClient.invalidateQueries({
        queryKey: ["task-bookmark-note"],
      });
      return;
    }
    if (event.type === "task-draft-note") {
      void queryClient.invalidateQueries({
        queryKey: ["task-draft-note"],
      });
      return;
    }
    if (event.type === "works-organization") {
      void queryClient.invalidateQueries({
        queryKey: ["works-organization"],
      });
      return;
    }
    if (event.type === "task-note") {
      void queryClient.invalidateQueries({
        queryKey: ["task-note", event.taskNoteId],
      });
      void queryClient.invalidateQueries({ queryKey: ["task-notes"] });
      void queryClient.invalidateQueries({ queryKey: ["issues"] });
      return;
    }
    if (event.type === "task-notes-directory") {
      resetTaskNotes(queryClient);
      void queryClient.invalidateQueries({
        queryKey: ["task-notes-directory"],
      });
      return;
    }
    if (event.type === "agent-memory") {
      void queryClient.invalidateQueries({
        queryKey: ["agent-memory", event.nodeId ?? "", event.agentId],
      });
      void queryClient.invalidateQueries({ queryKey: ["agent-memory"] });
      return;
    }
    if (event.type === "automation-memory") {
      if (event.automationId) {
        void queryClient.invalidateQueries({
          queryKey: ["automation-memory", event.automationId],
        });
      }
      void queryClient.invalidateQueries({ queryKey: ["automation-memory"] });
      return;
    }
    if (event.type === "issues") {
      void queryClient.invalidateQueries({ queryKey: ["issues"] });
      return;
    }
    if (event.type === "run" && event.run) {
      const run: Run = {
        ...event.run,
        items: Array.isArray(event.run.items) ? event.run.items : [],
        attachments: Array.isArray(event.run.attachments)
          ? event.run.attachments
          : [],
      };
      if (run.automationId) {
        const runKey = ["run", run.id];
        if (queryClient.getQueryState(runKey)) {
          void queryClient.cancelQueries({ queryKey: runKey });
          queryClient.setQueryData(runKey, run);
        }
        const historyKey = ["automation-runs", run.automationId];
        const occurrence = queryClient
          .getQueryData<AutomationRun[]>(historyKey)
          ?.find(({ execution }) => execution?.runId === run.id);
        if (
          queryClient.getQueryState(historyKey) &&
          (occurrence?.status !== run.status || !!occurrence?.canPause !== !!run.canPause || !active(run.status))
        ) {
          void queryClient.invalidateQueries({ queryKey: historyKey });
        }
        const feedKey = ["automation-runs"];
        const feedItem = queryClient
          .getQueryData<AutomationRun[]>(feedKey)
          ?.find(({ execution }) => execution?.runId === run.id);
        if (
          queryClient.getQueryState(feedKey) &&
          (!feedItem || feedItem.status !== run.status || !!feedItem.canPause !== !!run.canPause || !active(run.status))
        ) {
          void queryClient.invalidateQueries({ queryKey: feedKey });
        }
        const summary = queryClient
          .getQueryData<Automation[]>(["automations"])
          ?.find(({ id }) => id === run.automationId)
          ?.recentRuns?.find(({ runId }) => runId === run.id);
        if (summary && summary.status !== run.status) {
          void queryClient.invalidateQueries({ queryKey: ["automations"] });
        }
      } else if (
        run.sessionId &&
        !["steering", "steered"].includes(run.status)
      ) {
        const feedKey = ["automation-runs"];
        const matchedRuns = queryClient
          .getQueryData<AutomationRun[]>(feedKey)
          ?.filter((entry) => entry.execution?.sessionId === run.sessionId);
        if (
          matchedRuns?.some(
            (entry) =>
              entry.latestRunId !== run.id ||
              entry.latestStatus !== run.status ||
              !active(run.status),
          )
        ) {
          void queryClient.invalidateQueries({ queryKey: feedKey });
          for (const autoId of new Set(
            matchedRuns.map((entry) => entry.automationId),
          )) {
            void queryClient.invalidateQueries({
              queryKey: ["automation-runs", autoId],
            });
          }
        }
      }
      if (run.comparisonId) {
        const queryKey = ["comparison", run.comparisonId];
        const results = queryClient.getQueryData<ComparisonResult[]>(queryKey);
        if (!results) {
          // A snapshot requested before the first event can still be in flight.
          void queryClient.cancelQueries({ queryKey });
          void queryClient.invalidateQueries({ queryKey });
        } else {
          void queryClient.cancelQueries({ queryKey });
          queryClient.setQueryData<ComparisonResult[]>(queryKey, (old) =>
            old?.map((item) =>
              item.session.id === run.sessionId &&
              run.sequence >= item.run.sequence
                ? { ...item, run }
                : item,
            ),
          );
        }
      }
      if (run.superseded) {
        void queryClient.invalidateQueries({ queryKey: ["message-search"] });
        for (const queryKey of [
          ["chat", run.chatId],
          ["session", run.sessionId],
          ["attention-decision-context", run.sessionId],
        ]) {
          void queryClient.cancelQueries({ queryKey });
          void queryClient.invalidateQueries({ queryKey });
        }
        return;
      }
      const taskChanged =
        !!run.task ||
        queryClient.isFetching({ queryKey: ["issues"] }) > 0 ||
        queryClient
          .getQueryData<Issue[]>(["issues"])
          ?.some(({ execution }) =>
            execution
              ? execution.automationId
                ? execution.runId === run.id && execution.status !== run.status
                : !run.automationId &&
                  execution.sessionId === run.sessionId &&
                  (execution.runId !== run.id || execution.status !== run.status)
              : false,
          );
      if (taskChanged && !["steering", "steered"].includes(run.status)) {
        if (!active(run.status) || run.status === "waiting_user") {
          void queryClient.cancelQueries({ queryKey: ["issues"] });
        }
        void queryClient.invalidateQueries({ queryKey: ["issues"] });
      }
      // An older snapshot must not hide a pending request or a final outcome.
      const needsRefresh =
        (!active(run.status) && run.status !== "steering") ||
        run.status === "waiting_user";
      if (run.commandId) {
        rememberRunSendKey(run.id, run.commandId);
      }
      const eventNowMs = Date.now();
      if (!run.superseded) {
        markLiveRunWrite(run.id, eventNowMs);
      }
      if (needsRefresh) {
        void queryClient.invalidateQueries({ queryKey: ["run-steps", run.id] });
        void queryClient.invalidateQueries({
          queryKey: ["activity-detail", `/runs/${encodeURIComponent(run.id)}`],
        });
        void queryClient.invalidateQueries({
          queryKey: ["attention-decision-context", run.sessionId],
        });
        for (const queryKey of [
          ["overview"],
          ["chat", run.chatId],
          ["session", run.sessionId],
        ]) {
          void queryClient.cancelQueries({ queryKey });
        }
      }
      queryClient.setQueryData<Overview>(["overview"], (old) => {
        if (!old) return;
        const base = withAdvancedOverviewCursor(old, event.sequence);
        let runs = stripMatchingOptimisticRuns(old.runs, run);
        let changed = runs !== old.runs;
        const index = runs.findIndex((item) => item.id === run.id);
        if (!isLiveOverviewRun(run)) {
          if (index >= 0) {
            runs = runs.filter((item) => item.id !== run.id);
            changed = true;
          }
          if (run.status === "steered" && run.steerRunId) {
            const targetIdx = runs.findIndex((item) => item.id === run.steerRunId);
            if (targetIdx >= 0) {
              const patchedTarget = ensureSteeredUserItem(runs[targetIdx], run);
              if (patchedTarget !== runs[targetIdx]) {
                runs = runs.slice();
                runs[targetIdx] = patchedTarget;
                changed = true;
              }
            }
          }
          if (!changed) return base === old ? undefined : base;
          return { ...base, runs };
        }
        const merged =
          index >= 0 ? mergeRunSnapshot(run, runs[index]) : run;
        if (index < 0 || merged !== runs[index]) {
          runs = runs.slice();
          runs[index < 0 ? runs.length : index] = merged;
          changed = true;
        }
        if (!changed) return base === old ? undefined : base;
        return { ...base, runs };
      });
      patchHistoryQueries<InfiniteData<ChatView>>(
        queryClient,
        ["chat", run.chatId],
        (old) => updateHistoryRun(old, run),
      );
      patchHistoryQueries<InfiniteData<AgentTopicsView>>(
        queryClient,
        ["agent-topics", run.agentId],
        (old) => updateHistoryRun(old, run),
      );
      patchHistoryQueries<InfiniteData<SessionRuns>>(
        queryClient,
        ["session", run.sessionId, "runs"],
        (old) => updateHistoryRun(old, run),
      );
      if (run.status === "steered" && run.steerRunId) {
        patchHistoryQueries<InfiniteData<ChatView>>(
          queryClient,
          ["chat", run.chatId],
          (old) => patchSteeredTargetInHistory(old, run),
        );
        patchHistoryQueries<InfiniteData<SessionRuns>>(
          queryClient,
          ["session", run.sessionId, "runs"],
          (old) => patchSteeredTargetInHistory(old, run),
        );
      }
      const isLiveOrQueuedRun =
        !["steering", "steered"].includes(run.status) &&
        (active(run.status) ||
          run.status === "queued" ||
          run.status === "paused");
      let missingInTimeline = false;
      if (isLiveOrQueuedRun) {
        const missingInChat = queryClient
          .getQueryCache()
          .findAll({ queryKey: ["chat", run.chatId] })
          .some((query) => {
            if (query.state.isInvalidated || query.state.fetchStatus !== "idle")
              return false;
            const data = query.state.data as InfiniteData<ChatView> | undefined;
            if (!data?.pages?.length || data.pages[0]?.nextAfter) return false;
            if (
              data.pages.some((page) =>
                page.runs.some((item) => item.id === run.id),
              )
            ) {
              return false;
            }
            const isKnownTopicReply = data.pages.some(
              (page) =>
                page.sessions.some(
                  (s) => s.id === run.sessionId && s.kind === "topic",
                ) &&
                page.entries.some(
                  (e) => e.sessionId === run.sessionId && e.runId !== run.id,
                ),
            );
            return !isKnownTopicReply;
          });
        const missingInSessionRuns = queryClient
          .getQueryCache()
          .findAll({ queryKey: ["session", run.sessionId, "runs"] })
          .some((query) => {
            if (query.state.isInvalidated || query.state.fetchStatus !== "idle")
              return false;
            const data = query.state.data as
              | InfiniteData<SessionRuns>
              | undefined;
            if (!data?.pages?.length || data.pages[0]?.nextAfter) return false;
            return !data.pages.some((page) =>
              page.runs.some((item) => item.id === run.id),
            );
          });
        missingInTimeline = missingInChat || missingInSessionRuns;
      }
      if (
        !run.superseded &&
        !["steering", "steered", "cancelled"].includes(run.status) &&
        (run.operation === "topic" ||
          event.conversation?.kind === "topic" ||
          (run.operation === "main" && run.status !== "queued"))
      ) {
        const overviewData = queryClient.getQueryData<Overview>(["overview"]);
        const agentProfile = overviewData?.agents?.find(
          (item) => item.id === run.agentId,
        )?.profile;
        const seedKind: "topic" | "main" =
          run.operation === "topic" || event.conversation?.kind === "topic"
            ? "topic"
            : "main";
        const seedSession = buildSeedSession({
          run,
          kind: seedKind,
          scope: agentProfile,
          projectId: agentProfile?.projectId,
          conversation: event.conversation,
        });
        if (run.chatId) markLiveChatWrite(run.chatId, eventNowMs);
        if (run.agentId) markLiveAgentTopicsWrite(run.agentId, eventNowMs);
        patchHistoryQueries<InfiniteData<ChatView>>(
          queryClient,
          ["chat", run.chatId],
          (old) => appendRunToChatHistory(old, run, seedSession),
        );
        patchHistoryQueries<InfiniteData<AgentTopicsView>>(
          queryClient,
          ["agent-topics", run.agentId],
          (old) => appendRunToAgentTopicsHistory(old, run, seedSession),
        );
      }
      if (
        !run.superseded &&
        !["steering", "steered", "cancelled"].includes(run.status) &&
        (run.operation === "reply" ||
          run.operation === "topic" ||
          (run.operation === "main" && run.status !== "queued"))
      ) {
        if (run.sessionId) markLiveSessionWrite(run.sessionId, eventNowMs);
        patchHistoryQueries<InfiniteData<SessionRuns>>(
          queryClient,
          ["session", run.sessionId, "runs"],
          (old) => appendRunToSessionRuns(old, run),
        );
      }
      if (needsRefresh) {
        const agentFileSource = `/agents/${encodeURIComponent(run.agentId)}`;
        void queryClient.invalidateQueries({ queryKey: ["diff", run.agentId] });
        void queryClient.invalidateQueries({
          queryKey: ["changes", run.agentId],
        });
        void queryClient.invalidateQueries({
          queryKey: ["git-summary", run.agentId],
        });
        void queryClient.invalidateQueries({
          queryKey: ["git-roots", run.agentId],
        });
        void queryClient.invalidateQueries({
          queryKey: ["branches", run.agentId],
        });
        void queryClient.invalidateQueries({
          queryKey: ["commits", run.agentId],
        });
        void queryClient.invalidateQueries({
          queryKey: ["files", agentFileSource],
        });
        void queryClient.invalidateQueries({
          queryKey: ["file-search", agentFileSource],
        });
      }
      if (run.status === "starting" || needsRefresh || missingInTimeline) {
        if (run.status === "starting" || needsRefresh) {
          invalidateOverview(needsRefresh);
        }
        void queryClient.invalidateQueries({ queryKey: ["chat", run.chatId] });
        void queryClient.invalidateQueries({
          queryKey: ["agent-topics", run.agentId],
        });
        void queryClient.invalidateQueries({
          queryKey: missingInTimeline && !needsRefresh && run.status !== "starting"
            ? ["session", run.sessionId, "runs"]
            : ["session", run.sessionId],
        });
        refreshedHistory = needsRefresh || missingInTimeline;
      }
    } else if (event.type === "request" && event.request) {
      const request: Request = {
        ...event.request,
        questions: Array.isArray(event.request.questions)
          ? event.request.questions
          : [],
      };
      const overviewState = queryClient.getQueryState<Overview>(["overview"]);
      void queryClient.cancelQueries({ queryKey: ["overview"] });
      if (overviewState?.data) {
        queryClient.setQueryData<Overview>(
          ["overview"],
          (old) =>
            old && {
              ...withAdvancedOverviewCursor(old, event.sequence),
              requests: [
                ...old.requests.filter((r) => r.id !== request.id),
                ...(request.status === "pending" ? [request] : []),
              ],
            },
        );
      }
      if (!overviewState?.data || overviewState.isInvalidated) {
        invalidateOverview(true);
      }
      patchHistoryQueries<InfiniteData<ChatView>>(
        queryClient,
        ["chat", request.chatId],
        (old) => updateHistoryRequest(old, request),
      );
      patchHistoryQueries<InfiniteData<AgentTopicsView>>(
        queryClient,
        ["agent-topics"],
        (old) => updateHistoryRequest(old, request),
      );
      patchHistoryQueries<InfiniteData<SessionRuns>>(
        queryClient,
        ["session", request.sessionId, "runs"],
        (old) => updateHistoryRequest(old, request),
      );
      queryClient.setQueriesData<ComparisonResult[]>(
        { queryKey: ["comparison"] },
        (old) => {
          if (!old) return;
          let changed = false;
          const next = old.map((result) => {
            if (result.run.id !== request.runId) return result;
            changed = true;
            const existing = result.requests ?? [];
            const index = existing.findIndex((item) => item.id === request.id);
            const requests = existing.slice();
            if (index >= 0) requests[index] = request;
            else requests.push(request);
            return { ...result, requests };
          });
          return changed ? next : undefined;
        },
      );
    } else if (event.type === "provider-usage") {
      void queryClient.invalidateQueries({ queryKey: ["provider-usage"] });
      void queryClient.invalidateQueries({ queryKey: ["peer-usage-overview"] });
    } else if (event.type === "cloud-devices") {
      void queryClient.invalidateQueries({ queryKey: ["remote"] });
    } else {
      if (
        event.type === "agents" ||
        event.type === "projects" ||
        event.type === "providers" ||
        event.type === "skills"
      ) {
        if (event.type !== "projects") {
          invalidatePeerComposerCache(queryClient);
        }
        void queryClient.invalidateQueries({ queryKey: ["skills"] });
        void queryClient.invalidateQueries({
          queryKey: ["skill-subscriptions"],
        });
        void queryClient.invalidateQueries({
          queryKey: ["skill-update-settings"],
        });
      }
      if (event.type === "projects") {
        void queryClient.invalidateQueries({ queryKey: ["projects"] });
      }
      if (event.type === "projects" || event.type === "worktrees") {
        void queryClient.invalidateQueries({ queryKey: ["working-copies"] });
        void queryClient.invalidateQueries({ queryKey: ["worktrees"] });
        void queryClient.invalidateQueries({ queryKey: ["worktree-options"] });
      }
      if (event.type === "providers" || event.type === "plugins") {
        invalidatePeerComposerCache(queryClient);
        void queryClient.invalidateQueries({ queryKey: ["plugins"] });
        void queryClient.invalidateQueries({
          queryKey: ["plugin-update-settings"],
        });
        void queryClient.invalidateQueries({ queryKey: ["plugin-market"] });
        void queryClient.invalidateQueries({ queryKey: ["providers"] });
        void queryClient.invalidateQueries({ queryKey: ["models"] });
      }
      if (event.type === "mcp-servers") {
        void queryClient.invalidateQueries({ queryKey: ["automation-environment"] });
        void queryClient.invalidateQueries({ queryKey: ["mcp-servers"] });
      }
      if (event.type === "text-generators") {
        void queryClient.invalidateQueries({ queryKey: ["text-generators"] });
      }
      if (event.type === "text-generation-settings") {
        void queryClient.invalidateQueries({
          queryKey: ["text-generation-settings"],
        });
      }
      if (event.type === "plugins") {
        void queryClient.invalidateQueries({ queryKey: ["task-sources"] });
        void queryClient.invalidateQueries({ queryKey: ["automations"] });
        void queryClient.invalidateQueries({ queryKey: ["channel"] });
      }
      if (event.type === "run") {
        // Steady-state background running checkpoints only advance conversation
        // preview/unread metadata (patched in place below) and do not need a
        // full /api/overview reload when run status, waiting, and canPause hold.
        const prevOverview = queryClient.getQueryData<Overview>(["overview"]);
        const existingRun =
          event.runId && Array.isArray(prevOverview?.runs)
            ? prevOverview.runs.find((item) => item.id === event.runId)
            : undefined;
        const steadyRunningCheckpoint =
          Boolean(existingRun) &&
          existingRun!.status === "running" &&
          event.runStatus === "running" &&
          !event.runWaiting &&
          !(existingRun!.waitingOn && existingRun!.waitingOn.length > 0) &&
          event.runModelQueuePosition === existingRun!.modelQueuePosition &&
          Boolean(event.runCanPause) === Boolean(existingRun!.canPause) &&
          !existingRun!.automationId &&
          !existingRun!.comparisonId;
        if (!steadyRunningCheckpoint) {
          invalidateOverview();
          if (
            event.chatId &&
            event.runStatus &&
            !active(event.runStatus) &&
            queryClient.getQueryState(["chat", event.chatId])
          ) {
            void queryClient.invalidateQueries({
              queryKey: ["chat", event.chatId],
            });
          }
          const taskChanged =
            Boolean(existingRun?.task) ||
            Boolean(event.conversation?.taskId) ||
            queryClient.isFetching({ queryKey: ["issues"] }) > 0 ||
            queryClient
              .getQueryData<Issue[]>(["issues"])
              ?.some(({ execution }) =>
                execution
                  ? execution.automationId
                    ? execution.runId === event.runId &&
                      execution.status !== event.runStatus
                    : !existingRun?.automationId &&
                      execution.sessionId ===
                        (event.sessionId ?? existingRun?.sessionId) &&
                      (execution.runId !== event.runId ||
                        execution.status !== event.runStatus)
                  : false,
              );
          if (
            taskChanged &&
            !["steering", "steered"].includes(event.runStatus ?? "")
          ) {
            void queryClient.invalidateQueries({
              queryKey: ["issues"],
            });
          }
        }
      } else {
        invalidateOverview();
      }
      if (event.type === "request") {
        void queryClient.invalidateQueries({ queryKey: ["issues"] });
        const sessionId = event.sessionId || event.conversation?.id;
        if (event.chatId) {
          void queryClient.cancelQueries({ queryKey: ["chat", event.chatId] });
          void queryClient.invalidateQueries({ queryKey: ["chat", event.chatId] });
        }
        if (sessionId) {
          void queryClient.cancelQueries({ queryKey: ["session", sessionId] });
          void queryClient.invalidateQueries({
            queryKey: ["session", sessionId],
          });
        }
        refreshedHistory = true;
      }
      if (event.type === "chats" || event.type === "queue")
        void queryClient.invalidateQueries({ queryKey: ["issues"] });
      if (event.type === "chats" && event.chatId) {
        void queryClient.invalidateQueries({ queryKey: ["chat", event.chatId] });
        void queryClient.invalidateQueries({ queryKey: ["agent-topics"] });
      }
      if (event.type === "queue") {
        invalidatePeerSessionCache(queryClient, event.sessionId);
        void queryClient.invalidateQueries({
          queryKey: event.chatId ? ["chat", event.chatId] : ["chat"],
        });
        void queryClient.invalidateQueries({
          queryKey: event.agentId
            ? ["agent-topics", event.agentId]
            : ["agent-topics"],
        });
        void queryClient.invalidateQueries({
          queryKey: event.sessionId ? ["session", event.sessionId] : ["session"],
        });
      }
    }
    // Cancellation above can restore a pre-event snapshot. Apply the sidebar
    // projection afterwards so a failed refetch cannot erase a new result.
    if (event.conversation) {
      const conversation = event.conversation;
      const prevOverview = queryClient.getQueryData<Overview>(["overview"]);
      const prevConversations = Array.isArray(prevOverview?.conversations)
        ? prevOverview.conversations
        : undefined;
      const prevUnread =
        prevConversations?.find((item) => item.id === conversation.id)
          ?.unreadSequence ?? 0;
      const unreadAdvanced =
        Boolean(prevConversations) && conversation.unreadSequence > prevUnread;
      if (!refreshedHistory) {
        if (unreadAdvanced) {
          if (conversation.chatId) {
            void queryClient.cancelQueries({
              queryKey: ["chat", conversation.chatId],
            });
            void queryClient.invalidateQueries({
              queryKey: ["chat", conversation.chatId],
            });
          }
          if (conversation.agentId) {
            void queryClient.invalidateQueries({
              queryKey: ["agent-topics", conversation.agentId],
            });
          }
          void queryClient.cancelQueries({
            queryKey: ["session", conversation.id],
          });
          void queryClient.invalidateQueries({
            queryKey: ["session", conversation.id],
          });
        } else {
          const sessionRunsKey = ["session", conversation.id, "runs"];
          if (
            hasStaleCachedCursor(
              queryClient,
              sessionRunsKey,
              conversation.unreadSequence,
            )
          ) {
            void queryClient.invalidateQueries({
              queryKey: ["session", conversation.id],
            });
          }
          if (
            conversation.chatId &&
            hasStaleCachedCursor(
              queryClient,
              ["chat", conversation.chatId],
              conversation.unreadSequence,
            )
          ) {
            void queryClient.invalidateQueries({
              queryKey: ["chat", conversation.chatId],
            });
          }
        }
      }
      const overviewQuery = queryClient
        .getQueryCache()
        .find({ queryKey: ["overview"] });
      const wasInvalidated = overviewQuery?.state.isInvalidated ?? false;
      const updatedAt = overviewQuery?.state.dataUpdatedAt ?? 0;
      queryClient.setQueryData<Overview>(
        ["overview"],
        (old) => {
          if (!old) return;
          const base = withAdvancedOverviewCursor(old, event.sequence);
          const index = old.conversations.findIndex(
            (item) => item.id === conversation.id,
          );
          if (
            index >= 0 &&
            sameConversation(old.conversations[index], conversation)
          ) {
            return base;
          }
          // Streaming updates replace in place so sidebar rows do not move.
          const conversations =
            index >= 0
              ? old.conversations.map((item, i) =>
                  i === index ? conversation : item,
                )
              : [...old.conversations, conversation];
          return { ...base, conversations };
        },
        updatedAt > 0 ? { updatedAt } : undefined,
      );
      if (wasInvalidated && overviewQuery) {
        overviewQuery.setState({ isInvalidated: true });
      }
    } else {
      advanceOverviewCursorInCache(queryClient, event.sequence);
    }
    });
  };

  let gapInvalidationScheduled = false;
  const invalidateAll = () => {
    resetHostProgress();
    invalidatePeerSessionCache(queryClient);
    invalidatePeerComposerCache(queryClient);
    if (gapInvalidationScheduled || closed) return;
    gapInvalidationScheduled = true;
    queueMicrotask(() => {
      gapInvalidationScheduled = false;
      if (!closed) {
        void queryClient.invalidateQueries();
      }
    });
  };

  const invalidateChatScope = (chatId: string) => {
    void queryClient.invalidateQueries({
      queryKey: ["chat", chatId],
    });
    const overview = queryClient.getQueryData<Overview>(["overview"]);
    const sessionIds = new Set<string>();
    const agentIds = new Set<string>();
    for (const conv of overview?.conversations ?? []) {
      if (conv.chatId === chatId) {
        if (conv.id) sessionIds.add(conv.id);
        if (conv.agentId) agentIds.add(conv.agentId);
      }
    }
    for (const chat of overview?.chats ?? []) {
      if (chat.id === chatId && chat.agentId) {
        agentIds.add(chat.agentId);
      }
    }
    for (const q of queryClient.getQueryCache().getAll()) {
      if (
        q.queryKey[0] === "session" &&
        typeof q.queryKey[1] === "string" &&
        q.queryKey[1]
      ) {
        const sid = q.queryKey[1];
        if (sessionIds.has(sid)) continue;
        const info = queryClient.getQueryData<SessionView>([
          "session",
          sid,
          "info",
        ]);
        if (info?.session.chatId === chatId) {
          sessionIds.add(sid);
          if (info.session.agentId) agentIds.add(info.session.agentId);
        }
      }
    }
    for (const sid of sessionIds) {
      void queryClient.invalidateQueries({
        queryKey: ["session", sid],
      });
    }
    if (agentIds.size > 0) {
      for (const agentId of agentIds) {
        void queryClient.invalidateQueries({
          queryKey: ["agent-topics", agentId],
        });
      }
    } else {
      void queryClient.invalidateQueries({
        queryKey: ["agent-topics"],
      });
    }
    invalidateOverview(true);
  };

  const connectStartedAt = Date.now();
  let overviewInitialSubDone = false;
  let overviewSubAt = 0;
  const unsubOverview = subscribeChannel<Event>(rt.wsPath, rt.overviewChannel, {
    onMessage: handleEvent,
    onGap: invalidateAll,
    onSubscribed: ({ wasRecovering }) => {
      if (wasRecovering) {
        resetHostProgress();
        return;
      }
      if (overviewInitialSubDone) return;
      overviewInitialSubDone = true;
      overviewSubAt = Date.now();
      // Close any bootstrap gap if overview was fetched before connectEvents
      // started (e.g. stale pre-seed or offline resume) or has an active run,
      // while avoiding a redundant 2nd full SQLite dump for idle hosts on cold start.
      const state = queryClient.getQueryState<Overview>(["overview"]);
      if (state && state.dataUpdatedAt > 0) {
        const hasActiveRun = Boolean(
          state.data?.runs?.some((run) => active(run.status)),
        );
        const needsRevalidate =
          state.isInvalidated ||
          hasActiveRun ||
          state.dataUpdatedAt < connectStartedAt;
        if (needsRevalidate) {
          invalidateOverview(true);
        }
      }
    },
  });
  const subscribeWorks = peer?.node?.accessLevel !== "chat";
  const unsubWorks = subscribeWorks
    ? subscribeChannel<Event>(rt.wsPath, rt.worksChannel, {
        onMessage: handleEvent,
        onGap: invalidateAll,
      })
    : () => {};

  // Automatically subscribe/unsubscribe active ["chat", chatId] channels over
  // the exact same multiplexed Centrifuge WebSocket. Keep inactive chat
  // subscriptions warm briefly so quick back-and-forth switches do not
  // unsubscribe and trigger a full chat refetch on return.
  const chatUnsubGraceMs = 60_000;
  const chatSubs = new Map<string, () => void>();
  const liveSubs = new Map<string, () => void>();
  const pendingChatUnsubs = new Map<string, ReturnType<typeof setTimeout>>();
  const syncActiveChats = () => {
    const activeChatIds = new Set<string>();
    const overview = queryClient.getQueryData<Overview>(["overview"]);
    for (const q of queryClient.getQueryCache().getAll()) {
      if (q.getObserversCount() <= 0) continue;
      if (
        q.queryKey[0] === "chat" &&
        typeof q.queryKey[1] === "string" &&
        q.queryKey[1]
      ) {
        activeChatIds.add(q.queryKey[1]);
      } else if (
        q.queryKey[0] === "session" &&
        typeof q.queryKey[1] === "string" &&
        q.queryKey[1]
      ) {
        const sessionId = q.queryKey[1];
        const convChatId = overview?.conversations.find(
          (item) => item.id === sessionId,
        )?.chatId;
        if (convChatId) {
          activeChatIds.add(convChatId);
        } else {
          const info = queryClient.getQueryData<SessionView>([
            "session",
            sessionId,
            "info",
          ]);
          if (info?.session.chatId) activeChatIds.add(info.session.chatId);
        }
      } else if (
        q.queryKey[0] === "agent-topics" &&
        typeof q.queryKey[1] === "string" &&
        q.queryKey[1]
      ) {
        const agentId = q.queryKey[1];
        // Persisted events for idle historical chats already arrive on the
        // overview channel; only attach per-chat / live-progress subscriptions
        // for chats that currently have an active/live run for this agent.
        if (overview) {
          for (const run of overview.runs) {
            if (run.agentId === agentId && run.chatId) {
              activeChatIds.add(run.chatId);
            }
          }
        }
      }
    }
    for (const [chatId, stopLive] of liveSubs) {
      if (!activeChatIds.has(chatId)) {
        stopLive();
        liveSubs.delete(chatId);
      }
    }
    for (const chatId of chatSubs.keys()) {
      if (activeChatIds.has(chatId)) {
        const timer = pendingChatUnsubs.get(chatId);
        if (timer !== undefined) {
          clearTimeout(timer);
          pendingChatUnsubs.delete(chatId);
        }
      } else if (!pendingChatUnsubs.has(chatId)) {
        const timer = setTimeout(() => {
          pendingChatUnsubs.delete(chatId);
          const stop = chatSubs.get(chatId);
          if (stop) {
            stop();
            chatSubs.delete(chatId);
          }
        }, chatUnsubGraceMs);
        pendingChatUnsubs.set(chatId, timer);
      }
    }
    for (const chatId of activeChatIds) {
      if (!chatSubs.has(chatId)) {
        let chatInitialSubDone = false;
        const stopChat = subscribeChannel<Event>(
          rt.wsPath,
          rt.chatChannel(chatId),
          {
            onMessage: handleEvent,
            onGap: () => {
              invalidateChatScope(chatId);
            },
            onSubscribed: ({ wasRecovering }) => {
              if (wasRecovering || chatInitialSubDone) return;
              chatInitialSubDone = true;
              const overview = queryClient.getQueryData<Overview>(["overview"]);
              const overviewHasActiveRun = Boolean(
                overview?.runs.some(
                  (run) => run.chatId === chatId && active(run.status),
                ),
              );
              const maxUnread =
                overview?.conversations.reduce(
                  (max, conv) =>
                    conv.chatId === chatId && conv.unreadSequence > max
                      ? conv.unreadSequence
                      : max,
                  0,
                ) ?? 0;

              // Overview already receives every persisted chat event once its
              // WS subscription is active. Revalidate cached chat, session, and
              // agent-topics snapshots on initial chat-channel attach if overview
              // was not yet live when fetched, an active run exists (ephemeral
              // live progress), or overview already knows a newer sequence.
              const chatState = queryClient.getQueryState<
                InfiniteData<ChatView>
              >(["chat", chatId]);
              if (chatState && chatState.dataUpdatedAt > 0) {
                const hasActiveRun =
                  overviewHasActiveRun ||
                  Boolean(
                    chatState.data?.pages.some((page) =>
                      page.runs.some((run) => active(run.status)),
                    ),
                  );
                const needsRevalidate =
                  !overviewInitialSubDone ||
                  chatState.dataUpdatedAt < overviewSubAt ||
                  chatState.isInvalidated ||
                  hasActiveRun ||
                  hasStaleCachedCursor(queryClient, ["chat", chatId], maxUnread);
                if (needsRevalidate) {
                  void queryClient.invalidateQueries({
                    queryKey: ["chat", chatId],
                  });
                }
              }

              const chatAgentIds = new Set<string>();
              for (const chat of overview?.chats ?? []) {
                if (chat.id === chatId && chat.agentId) {
                  chatAgentIds.add(chat.agentId);
                }
              }
              for (const conv of overview?.conversations ?? []) {
                if (conv.chatId === chatId && conv.agentId) {
                  chatAgentIds.add(conv.agentId);
                }
              }

              const invalidatedSessions = new Set<string>();
              const invalidatedAgentTopics = new Set<string>();
              for (const q of queryClient.getQueryCache().getAll()) {
                if (q.getObserversCount() <= 0 || q.state.dataUpdatedAt <= 0) {
                  continue;
                }
                if (
                  q.queryKey[0] === "session" &&
                  typeof q.queryKey[1] === "string" &&
                  q.queryKey[1]
                ) {
                  const sid = q.queryKey[1];
                  if (invalidatedSessions.has(sid)) continue;
                  const conv = overview?.conversations.find(
                    (item) => item.id === sid,
                  );
                  const info = queryClient.getQueryData<SessionView>([
                    "session",
                    sid,
                    "info",
                  ]);
                  const sessionChatId = conv?.chatId ?? info?.session.chatId;
                  if (sessionChatId !== chatId) continue;
                  const sessionRunsData =
                    q.queryKey[2] === "runs"
                      ? (q.state.data as InfiniteData<SessionRuns> | undefined)
                      : undefined;
                  const sessionHasActiveRun =
                    overviewHasActiveRun ||
                    Boolean(
                      sessionRunsData?.pages.some((page) =>
                        page.runs.some((run) => active(run.status)),
                      ),
                    );
                  const sessionUnread = conv?.unreadSequence ?? maxUnread;
                  const needsRevalidate =
                    !overviewInitialSubDone ||
                    q.state.dataUpdatedAt < overviewSubAt ||
                    q.state.isInvalidated ||
                    sessionHasActiveRun ||
                    (q.queryKey[2] === "runs" &&
                      hasStaleCachedCursor(
                        queryClient,
                        q.queryKey,
                        sessionUnread,
                      ));
                  if (needsRevalidate) {
                    invalidatedSessions.add(sid);
                    void queryClient.invalidateQueries({
                      queryKey: ["session", sid],
                    });
                  }
                } else if (
                  q.queryKey[0] === "agent-topics" &&
                  typeof q.queryKey[1] === "string" &&
                  q.queryKey[1]
                ) {
                  const agentId = q.queryKey[1];
                  if (invalidatedAgentTopics.has(agentId)) continue;
                  const data = q.state.data as
                    | InfiniteData<AgentTopicsView>
                    | undefined;
                  const belongsToChat =
                    chatAgentIds.has(agentId) ||
                    Boolean(
                      data?.pages.some((page) =>
                        (page.chats ?? []).some((chat) => chat.id === chatId),
                      ),
                    );
                  if (!belongsToChat) continue;
                  const hasActiveRun =
                    overviewHasActiveRun ||
                    Boolean(
                      data?.pages.some((page) =>
                        page.runs.some((run) => active(run.status)),
                      ),
                    );
                  const needsRevalidate =
                    !overviewInitialSubDone ||
                    q.state.dataUpdatedAt < overviewSubAt ||
                    q.state.isInvalidated ||
                    hasActiveRun ||
                    hasStaleCachedCursor(queryClient, q.queryKey, maxUnread);
                  if (needsRevalidate) {
                    invalidatedAgentTopics.add(agentId);
                    void queryClient.invalidateQueries({
                      queryKey: ["agent-topics", agentId],
                    });
                  }
                }
              }
            },
          },
        );
        chatSubs.set(chatId, stopChat);
      }
      if (!liveSubs.has(chatId)) {
        const stopLive = subscribeChannel<Event>(
          rt.wsPath,
          rt.liveChannel(chatId),
          {
            onMessage: handleEvent,
          },
        );
        liveSubs.set(chatId, stopLive);
      }
    }
  };

  syncActiveChats();
  const unsubCache = queryClient.getQueryCache().subscribe((event) => {
    if (applyingProgress) return;
    const head = event.query.queryKey[0];
    if (
      (head === "chat" ||
        head === "session" ||
        head === "agent-topics" ||
        head === "overview") &&
      (event.type === "observerAdded" ||
        event.type === "observerRemoved" ||
        event.type === "removed" ||
        (event.type === "updated" &&
          (head === "agent-topics" ||
            head === "overview" ||
            (head === "session" && event.query.queryKey[2] === "info"))))
    ) {
      syncActiveChats();
    }
  });

  return () => {
    closed = true;
    resetHostProgress();
    if (overviewRefetchTimer !== undefined) {
      clearTimeout(overviewRefetchTimer);
      overviewRefetchTimer = undefined;
    }
    if (progressFrame !== undefined) {
      cancelAnimationFrame(progressFrame);
      progressFrame = undefined;
    }
    pendingProgress.clear();
    unsubCache();
    for (const timer of pendingChatUnsubs.values()) clearTimeout(timer);
    pendingChatUnsubs.clear();
    for (const stop of liveSubs.values()) stop();
    liveSubs.clear();
    for (const stop of chatSubs.values()) stop();
    chatSubs.clear();
    unsubOverview();
    unsubWorks();
  };
}
