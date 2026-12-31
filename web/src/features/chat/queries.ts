import { useCallback, useEffect, useRef, useState, type PointerEvent } from "react";
import {
  infiniteQueryOptions,
  queryOptions,
  useQuery,
  useQueryClient,
  type InfiniteData,
  type QueryClient,
} from "@tanstack/react-query";
import {
  clientApi,
  fetchLocalOverview,
  getClientPeer,
  localQueryClient,
  syncOverviewRunItems,
} from "@/api/client";
import { MaxHistoryPageSize } from "@/api/hub.gen";
import type {
  AgentTopicsView,
  ChatDelegations,
  ChatView,
  ComparisonResult,
  Conversation,
  InheritedRuns,
  Overview,
  Run,
  SessionRuns,
  SessionView,
} from "@/api/types.gen";
import {
  reconcileAgentTopicsTailPage,
  reconcileChatViewTailPage,
  reconcileSessionRunsTailPage,
} from "@/api/sendCache";
import { preferredMainChat } from "@/components/workbench/chatHistoryModel";
import type { WorkspaceTab } from "@/components/workbench/useWorkspaces";
import { TOPIC_PREVIEW_RUN_LIMIT } from "./topicPreview";

export const initialHistoryPageSize = 12;
export const historyPageSize = MaxHistoryPageSize;
// Conversation histories are invalidated in real time by SSE/WebSocket events
// (and globally on reconnect reset), so keep cached pages warm across switches.
export const historyStaleTimeMs = 5 * 60_000;

const legacySessionClients = new WeakSet<QueryClient>();
const inflightLocalSessionViews = new WeakMap<
  QueryClient,
  Map<string, Promise<SessionView | undefined>>
>();

function getInflightLocalSessionMap(client: QueryClient) {
  let map = inflightLocalSessionViews.get(client);
  if (!map) {
    map = new Map();
    inflightLocalSessionViews.set(client, map);
  }
  return map;
}

function awaitWithSignal<T>(
  promise: Promise<T>,
  signal?: AbortSignal,
): Promise<T> {
  if (!signal) return promise;
  if (signal.aborted) {
    return Promise.reject(
      signal.reason ?? new DOMException("Aborted", "AbortError"),
    );
  }
  return new Promise<T>((resolve, reject) => {
    const onAbort = () =>
      reject(signal.reason ?? new DOMException("Aborted", "AbortError"));
    signal.addEventListener("abort", onAbort, { once: true });
    promise.then(
      (value) => {
        signal.removeEventListener("abort", onAbort);
        resolve(value);
      },
      (err) => {
        signal.removeEventListener("abort", onAbort);
        reject(err);
      },
    );
  });
}
type HistoryCursor =
  | { before: number }
  | { after: number }
  | { through: string };

function firstCursor(anchor?: string): HistoryCursor {
  return anchor ? { through: anchor } : { before: 0 };
}

function historyParams(cursor: HistoryCursor, firstSize: number) {
  const limit =
    "before" in cursor && !cursor.before ? firstSize : historyPageSize;
  const position =
    "through" in cursor
      ? `through=${encodeURIComponent(cursor.through)}`
      : "after" in cursor
        ? `after=${cursor.after}`
        : `before=${cursor.before}`;
  return `${position}&limit=${limit}&toolOutput=lazy&steps=lazy`;
}

const newerCursor = (page: {
  nextAfter?: number;
}): HistoryCursor | undefined =>
  page.nextAfter ? { after: page.nextAfter } : undefined;

export function useChatActivity(
  chatId: string,
  enabled: boolean,
  sessionId?: string,
) {
  const prevRef = useRef<
    | {
        chatId: string;
        sessionId?: string;
        agents: Overview["agents"];
        chats: Overview["chats"];
        conversations: Overview["conversations"];
        requests: Overview["requests"];
        result: {
          agents: Overview["agents"];
          chat: Overview["chats"][number] | undefined;
          conversations: Overview["conversations"];
          runs: Overview["runs"];
          runMeta: LiveRunMeta[];
          requests: Overview["requests"];
        };
      }
    | undefined
  >(undefined);
  return useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    enabled,
    subscribed: enabled,
    select: useCallback(
      (overview: Overview) => {
        const prev = prevRef.current;
        // A topic needs its own live text, but still needs cross-session requests.
        const runs = overview.runs.filter(
          (run) =>
            run.chatId === chatId &&
            (sessionId === undefined || run.sessionId === sessionId),
        );
        if (
          prev &&
          prev.chatId === chatId &&
          prev.sessionId === sessionId &&
          prev.agents === overview.agents &&
          prev.chats === overview.chats &&
          prev.conversations === overview.conversations &&
          prev.requests === overview.requests &&
          sameRunRefs(prev.result.runs, runs)
        ) {
          return prev.result;
        }
        const result = {
          agents: overview.agents,
          chat:
            prev && prev.chatId === chatId && prev.chats === overview.chats
              ? prev.result.chat
              : overview.chats.find((item) => item.id === chatId),
          conversations: overview.conversations,
          runs,
          // Topic summaries only consume metadata. Keep their inputs stable
          // while the timeline receives every text delta.
          runMeta:
            sessionId === undefined
              ? liveRunMetadata(runs, prev?.result.runMeta)
              : [],
          // Comparison Topics can belong to other Chats. Each reply selects its own run's requests.
          requests: overview.requests,
        };
        prevRef.current = {
          chatId,
          sessionId,
          agents: overview.agents,
          chats: overview.chats,
          conversations: overview.conversations,
          requests: overview.requests,
          result,
        };
        return result;
      },
      [chatId, sessionId],
    ),
  });
}

type AgentChatsOverviewResult = {
  agents: Overview["agents"];
  chats: Overview["chats"];
  conversations: Overview["conversations"];
  runs: {
    chatId: string;
    sessionId: string;
    status: Run["status"];
    waiting: boolean;
    waitingBlocked: boolean;
    quiet: boolean | undefined;
    localDelegation: boolean | undefined;
  }[];
  requests: Overview["requests"];
  delegationSettings: Overview["delegationSettings"];
};

export function useAgentChatsOverview(agentId: string, enabled: boolean) {
  const prevRef = useRef<
    | {
        agentId: string;
        agents: Overview["agents"];
        chats: Overview["chats"];
        conversations: Overview["conversations"];
        requests: Overview["requests"];
        delegationSettings: Overview["delegationSettings"];
        result: AgentChatsOverviewResult;
      }
    | undefined
  >(undefined);
  return useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    enabled,
    subscribed: enabled,
    select: useCallback(
      (overview: Overview): AgentChatsOverviewResult => {
        const prev = prevRef.current;
        if (
          prev &&
          prev.agentId === agentId &&
          prev.agents === overview.agents &&
          prev.chats === overview.chats &&
          prev.conversations === overview.conversations &&
          prev.requests === overview.requests &&
          prev.delegationSettings === overview.delegationSettings
        ) {
          let matchIndex = 0;
          let sameRuns = true;
          const prevRuns = prev.result.runs;
          for (const run of overview.runs) {
            if (run.agentId !== agentId) continue;
            const prevRun = prevRuns[matchIndex++];
            if (
              !prevRun ||
              prevRun.chatId !== run.chatId ||
              prevRun.sessionId !== run.sessionId ||
              prevRun.status !== run.status ||
              prevRun.waiting !==
                (run.status === "queued" && Boolean(run.waitingOn?.length)) ||
              prevRun.waitingBlocked !==
                Boolean(run.waitingOn?.some((d) => d.blocked)) ||
              prevRun.quiet !== run.quiet ||
              prevRun.localDelegation !== run.localDelegation
            ) {
              sameRuns = false;
              break;
            }
          }
          if (sameRuns && matchIndex === prevRuns.length) {
            return prev.result;
          }
        }
        const chats = overview.chats.filter((chat) => chat.agentId === agentId);
        const chatIds = new Set(chats.map((chat) => chat.id));
        const result: AgentChatsOverviewResult = {
          agents: overview.agents,
          chats,
          conversations: overview.conversations.filter(
            (conversation) => conversation.agentId === agentId,
          ),
          // Project only chat-strip status metadata so streaming run.items
          // updates in background chats of the same agent do not re-render Chat.
          runs: overview.runs
            .filter((run) => run.agentId === agentId)
            .map((run) => ({
              chatId: run.chatId,
              sessionId: run.sessionId,
              status: run.status,
              waiting:
                run.status === "queued" && Boolean(run.waitingOn?.length),
              waitingBlocked: Boolean(run.waitingOn?.some((d) => d.blocked)),
              quiet: run.quiet,
              localDelegation: run.localDelegation,
            })),
          requests: overview.requests.filter((req) => chatIds.has(req.chatId)),
          delegationSettings: overview.delegationSettings,
        };
        prevRef.current = {
          agentId,
          agents: overview.agents,
          chats: overview.chats,
          conversations: overview.conversations,
          requests: overview.requests,
          delegationSettings: overview.delegationSettings,
          result,
        };
        return result;
      },
      [agentId],
    ),
  });
}

export type LiveRunMeta = Omit<Run, "items">;

function sameRunMeta(prev: LiveRunMeta, run: Run): boolean {
  const prevKeys = Object.keys(prev) as (keyof LiveRunMeta)[];
  for (const key of prevKeys) {
    if (prev[key] !== run[key]) return false;
  }
  const runKeyCount = Object.keys(run).length - (Object.hasOwn(run, "items") ? 1 : 0);
  return runKeyCount === prevKeys.length;
}

function liveRunMetadata(
  runs: Run[],
  previous?: LiveRunMeta[],
  agentId?: string,
): LiveRunMeta[] {
  let index = 0;
  let changed: LiveRunMeta[] | undefined;
  for (const run of runs) {
    if (agentId !== undefined && run.agentId !== agentId) continue;
    const prev = previous?.[index];
    if (!changed && prev && sameRunMeta(prev, run)) {
      index++;
      continue;
    }
    changed ??= previous?.slice(0, index) ?? [];
    const { items: _items, ...meta } = run;
    changed.push(meta);
  }
  if (changed) return changed;
  return previous?.length === index ? previous : previous?.slice(0, index) ?? [];
}

export function useAgentLiveRunsMeta(agentId: string, enabled: boolean) {
  const prevRef = useRef<{ agentId: string; result: LiveRunMeta[] } | undefined>(
    undefined,
  );
  return useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    enabled,
    subscribed: enabled,
    select: useCallback(
      (overview: Overview): LiveRunMeta[] => {
        const prev = prevRef.current;
        const result = liveRunMetadata(
          overview.runs,
          prev?.agentId === agentId ? prev.result : undefined,
          agentId,
        );
        if (prev?.result === result) return result;
        prevRef.current = { agentId, result };
        return result;
      },
      [agentId],
    ),
  });
}

const emptySessionLiveRuns: Run[] = [];

function sessionRunsFor(
  overview: Overview | undefined,
  sessionId: string,
): Run[] {
  if (!overview?.runs.length) return emptySessionLiveRuns;
  let result: Run[] | undefined;
  for (const run of overview.runs) {
    if (run.sessionId !== sessionId) continue;
    if (!result) result = [run];
    else result.push(run);
  }
  return result ?? emptySessionLiveRuns;
}

function sameRunRefs(a: readonly Run[], b: readonly Run[]): boolean {
  if (a === b) return true;
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function sameRunStructure(a: readonly Run[], b: readonly Run[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    const prev = a[i];
    const next = b[i];
    if (
      prev.id !== next.id ||
      prev.status !== next.status ||
      prev.modelQueuePosition !== next.modelQueuePosition ||
      prev.pauseRequested !== next.pauseRequested ||
      prev.error !== next.error
    ) {
      return false;
    }
  }
  return true;
}

/**
 * Subscribes to live streaming Run updates for a single session, throttling
 * text-only streaming deltas while delivering lifecycle/status changes
 * immediately so background Topic cards never trigger 60fps list re-renders.
 */
export function useSessionLiveRuns(
  sessionId: string,
  enabled: boolean,
  throttleMs = 250,
): Run[] {
  const queryClient = useQueryClient();
  const [runs, setRuns] = useState<Run[]>(() =>
    enabled
      ? sessionRunsFor(queryClient.getQueryData<Overview>(["overview"]), sessionId)
      : emptySessionLiveRuns,
  );
  const committedRef = useRef<Run[]>(runs);
  committedRef.current = runs;

  useEffect(() => {
    if (!enabled) {
      if (committedRef.current.length > 0) {
        committedRef.current = emptySessionLiveRuns;
        setRuns(emptySessionLiveRuns);
      }
      return;
    }
    let lastCommitAt = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let pending: Run[] | undefined;

    const commit = (next: Run[]) => {
      pending = undefined;
      if (timer !== undefined) {
        clearTimeout(timer);
        timer = undefined;
      }
      if (sameRunRefs(committedRef.current, next)) return;
      lastCommitAt = performance.now();
      committedRef.current = next;
      setRuns(next);
    };

    const sync = () => {
      const next = sessionRunsFor(
        queryClient.getQueryData<Overview>(["overview"]),
        sessionId,
      );
      if (sameRunRefs(committedRef.current, next)) {
        pending = undefined;
        return;
      }
      const structuralChange = !sameRunStructure(committedRef.current, next);
      const elapsed = performance.now() - lastCommitAt;
      if (structuralChange || elapsed >= throttleMs) {
        commit(next);
        return;
      }
      pending = next;
      if (timer === undefined) {
        timer = setTimeout(() => {
          timer = undefined;
          if (pending) commit(pending);
        }, Math.max(16, throttleMs - elapsed));
      }
    };

    sync();
    const unsubscribe = queryClient.getQueryCache().subscribe((event) => {
      if (event.type !== "updated") return;
      if (event.query.queryKey[0] !== "overview") return;
      sync();
    });
    return () => {
      unsubscribe();
      if (timer !== undefined) clearTimeout(timer);
    };
  }, [enabled, queryClient, sessionId, throttleMs]);

  return enabled ? runs : emptySessionLiveRuns;
}

export function chatDelegationsQuery(chatId: string) {
  return queryOptions({
    queryKey: ["delegations", chatId],
    staleTime: historyStaleTimeMs,
    queryFn: ({ client, signal }) =>
      clientApi<ChatDelegations>(
        client,
        `/chats/${chatId}/delegations`,
        undefined,
        "GET",
        signal,
      ),
  });
}

export function comparisonQuery(id: string) {
  return queryOptions({
    queryKey: ["comparison", id],
    queryFn: ({ client, signal }) =>
      clientApi<ComparisonResult[]>(
        client,
        `/comparisons/${id}?toolOutput=lazy&steps=lazy`,
        undefined,
        "GET",
        signal,
      ),
  });
}

export function chatQuery(chatId: string, anchor?: string) {
  return infiniteQueryOptions({
    queryKey: anchor ? ["chat", chatId, "around", anchor] : ["chat", chatId],
    staleTime: historyStaleTimeMs,
    initialPageParam: firstCursor(anchor),
    queryFn: async ({ client, pageParam, signal }) => {
      const requestedAt = Date.now();
      const raw = await clientApi<ChatView>(
        client,
        `/chats/${chatId}?${historyParams(pageParam, initialHistoryPageSize)}`,
        undefined,
        "GET",
        signal,
      );
      const isTail = "before" in pageParam && !pageParam.before;
      const existing = isTail
        ? client.getQueryData<InfiniteData<ChatView>>(
            anchor ? ["chat", chatId, "around", anchor] : ["chat", chatId],
          )
        : undefined;
      const page = isTail
        ? reconcileChatViewTailPage(existing, raw, requestedAt)
        : raw;
      if (page.runs?.length) syncOverviewRunItems(client, page.runs);
      return page;
    },
    getNextPageParam: (page): HistoryCursor | undefined =>
      page.hasMore && page.entries[0]
        ? { before: page.entries[0].sequence }
        : undefined,
    getPreviousPageParam: newerCursor,
  });
}

export function agentTopicsQuery(agentId: string, anchor?: string) {
  return infiniteQueryOptions({
    queryKey: anchor
      ? ["agent-topics", agentId, "around", anchor]
      : ["agent-topics", agentId],
    staleTime: historyStaleTimeMs,
    initialPageParam: firstCursor(anchor),
    queryFn: async ({ client, pageParam, signal }) => {
      const requestedAt = Date.now();
      const raw = await clientApi<AgentTopicsView>(
        client,
        `/agents/${encodeURIComponent(agentId)}/topics?${historyParams(pageParam, initialHistoryPageSize)}&includeMain=1`,
        undefined,
        "GET",
        signal,
      );
      const isTail = "before" in pageParam && !pageParam.before;
      const existing = isTail
        ? client.getQueryData<InfiniteData<AgentTopicsView>>(
            anchor
              ? ["agent-topics", agentId, "around", anchor]
              : ["agent-topics", agentId],
          )
        : undefined;
      const page = isTail
        ? reconcileAgentTopicsTailPage(agentId, existing, raw, requestedAt)
        : raw;
      if (page.runs?.length) syncOverviewRunItems(client, page.runs);
      return page;
    },
    getNextPageParam: (page): HistoryCursor | undefined =>
      page.hasMore && page.entries[0]
        ? { before: page.entries[0].sequence }
        : undefined,
    getPreviousPageParam: newerCursor,
  });
}

export function sessionQuery(sessionId: string) {
  return queryOptions({
    queryKey: ["session", sessionId, "info"],
    staleTime: historyStaleTimeMs,
    queryFn: async ({ client, signal }) => {
      if (!getClientPeer(client) && !legacySessionClients.has(client)) {
        const inflight = inflightLocalSessionViews.get(client)?.get(sessionId);
        if (inflight) {
          const coalesced = await awaitWithSignal(inflight, signal);
          if (coalesced) return coalesced;
        }
      }
      return clientApi<SessionView>(
        client,
        `/sessions/${sessionId}?toolOutput=lazy&steps=lazy`,
        undefined,
        "GET",
        signal,
      );
    },
  });
}

export function inheritedRunsQuery(sessionId: string) {
  return queryOptions({
    queryKey: ["session", sessionId, "inherited-runs"] as const,
    staleTime: historyStaleTimeMs,
    queryFn: ({ client, signal }) =>
      clientApi<InheritedRuns>(
        client,
        `/sessions/${encodeURIComponent(sessionId)}/inherited-runs`,
        undefined,
        "GET",
        signal,
      ),
  });
}

const DEFAULT_INHERITED_RUNS_LIMIT = 40;

export function seedOrPrefetchInheritedRuns(
  client: QueryClient,
  topic: SessionView,
  candidates: readonly Run[] | undefined,
) {
  const handoff = topic.session.handoffFrom;
  if (!handoff) return;
  const query = inheritedRunsQuery(topic.session.id);
  const expected = handoff.turnCount ?? 0;
  if (
    candidates &&
    expected > 0 &&
    expected <= DEFAULT_INHERITED_RUNS_LIMIT &&
    candidates.length === expected
  ) {
    client.setQueryData<InheritedRuns>(query.queryKey, {
      runs: [...candidates],
      total: candidates.length,
      truncated: false,
    });
    return;
  }
  void client.prefetchQuery(query);
}

export function sessionRunsQuery(
  sessionId: string,
  firstPageSize = historyPageSize,
  anchor?: string,
) {
  const baseKey = ["session", sessionId, "runs", firstPageSize];
  return infiniteQueryOptions({
    queryKey: anchor ? [...baseKey, "around", anchor] : baseKey,
    staleTime: historyStaleTimeMs,
    initialPageParam: firstCursor(anchor),
    queryFn: async ({ client, pageParam, signal }) => {
      const requestedAt = Date.now();
      const isTail = "before" in pageParam && !pageParam.before;
      const infoKey = sessionQuery(sessionId).queryKey;
      // Only cold topic opens need the root. A background history refresh
      // must never overwrite metadata updated by a newer session event.
      const wantSession =
        isTail &&
        firstPageSize === initialHistoryPageSize &&
        !getClientPeer(client) &&
        !client.getQueryData(infoKey) &&
        !legacySessionClients.has(client);
      const params = historyParams(pageParam, firstPageSize);
      const request = clientApi<SessionRuns>(
        client,
        `/sessions/${sessionId}/runs?${params}${wantSession ? "&includeSession=1" : ""}`,
        undefined,
        "GET",
        signal,
      );
      const inflight = wantSession
        ? getInflightLocalSessionMap(client)
        : undefined;
      const view =
        inflight &&
        request.then(
          (page) => (signal.aborted ? undefined : page.sessionView),
          () => undefined,
        );
      if (view) inflight?.set(sessionId, view);
      let raw: SessionRuns;
      try {
        raw = await request;
        signal.throwIfAborted();
      } finally {
        if (inflight && inflight.get(sessionId) === view)
          inflight.delete(sessionId);
      }
      if (wantSession && !raw.sessionView && raw.runs?.length) {
        legacySessionClients.add(client);
      }
      const existing = isTail
        ? client.getQueryData<InfiniteData<SessionRuns>>(
            anchor ? [...baseKey, "around", anchor] : baseKey,
          )
        : undefined;
      const page = isTail
        ? reconcileSessionRunsTailPage(sessionId, existing, raw, requestedAt)
        : raw;
      if (page.runs?.length) syncOverviewRunItems(client, page.runs);
      return page;
    },
    getNextPageParam: (page): HistoryCursor | undefined =>
      page.nextBefore ? { before: page.nextBefore } : undefined,
    getPreviousPageParam: newerCursor,
  });
}

export const topicHistoryQuery = (id: string, anchor?: string) =>
  sessionRunsQuery(id, initialHistoryPageSize, anchor);

export function topicPreviewQuery(sessionId: string) {
  return queryOptions({
    queryKey: ["session", sessionId, "preview"],
    staleTime: historyStaleTimeMs,
    queryFn: ({ client, signal }) =>
      clientApi<SessionRuns>(
        client,
        `/sessions/${sessionId}/runs?before=0&limit=${TOPIC_PREVIEW_RUN_LIMIT}&toolOutput=lazy&steps=lazy`,
        undefined,
        "GET",
        signal,
      ),
  });
}

export function prefetchConversation(
  tab: WorkspaceTab,
  client: QueryClient = localQueryClient,
) {
  if (tab.kind === "chats") {
    if (tab.chatMode === "chat") {
      if (tab.chatId) prefetchChat(tab.chatId, client);
    } else if (tab.chatMode !== "draft") {
      const raw = tab.id.startsWith("chats:")
        ? tab.id.slice("chats:".length)
        : "";
      let agentId = raw;
      if (raw.startsWith("node/")) {
        const rest = raw.slice(5);
        const slash = rest.indexOf("/");
        if (slash > 0 && slash < rest.length - 1) {
          agentId = rest.slice(slash + 1);
        }
      }
      if (agentId) prefetchAgentTopics(agentId, client);
    }
    if (tab.expandedTopicId)
      prefetchTopic(tab.expandedTopicId, tab.chatId, client);
  } else if (tab.kind === "chat") {
    prefetchChat(tab.id, client);
    if (tab.expandedTopicId) prefetchTopic(tab.expandedTopicId, tab.id, client);
  } else if (tab.kind === "topic") {
    prefetchTopic(tab.topic.sessionId, tab.topic.chatId, client);
  }
}

function shouldPrefetch(
  queryKey: readonly unknown[],
  client: QueryClient = localQueryClient,
) {
  const state = client.getQueryState(queryKey);
  if (!state) return true;
  if (state.fetchStatus === "fetching") return false;
  return state.dataUpdatedAt === 0 || state.isInvalidated;
}

export function prefetchAgentTopics(
  agentId: string,
  client: QueryClient = localQueryClient,
) {
  const query = agentTopicsQuery(agentId);
  if (shouldPrefetch(query.queryKey, client)) {
    void client.prefetchInfiniteQuery(query);
  }
}

export function prefetchChat(
  chatId: string,
  client: QueryClient = localQueryClient,
) {
  const query = chatQuery(chatId);
  if (shouldPrefetch(query.queryKey, client))
    void client.prefetchInfiniteQuery(query);
  const delegations = chatDelegationsQuery(chatId);
  if (shouldPrefetch(delegations.queryKey, client))
    void client.prefetchQuery(delegations);
}

function seedSessionInfoFromPages(
  client: QueryClient,
  infoKey: readonly unknown[],
  sessionId: string,
  pages: readonly (ChatView | AgentTopicsView)[],
  updatedAt: number,
): boolean {
  for (const page of pages) {
    const session = page.sessions.find((s) => s.id === sessionId);
    if (!session || session.sourceRunId) continue;
    // Topic cards always represent roots. Main Chat rows are individual turns,
    // so only the oldest page can establish which one started the session.
    if (session.kind === "main" && "chat" in page && page.hasMore) continue;
    const rootEntry = page.entries.find((e) => e.sessionId === sessionId);
    if (!rootEntry) continue;
    const root = page.runs.find((r) => r.id === rootEntry.runId);
    if (!root) continue;
    let info = session;
    if (session.kind === "main" && !session.title?.trim()) {
      const chat = "chat" in page
        ? page.chat
        : page.chats.find((item) => item.id === session.chatId);
      if (chat?.title) info = { ...session, title: chat.title };
    }
    client.setQueryData<SessionView>(
      infoKey,
      { session: info, root },
      updatedAt > 0 ? { updatedAt } : undefined,
    );
    return true;
  }
  return false;
}

export function seedSessionInfoFromCache(
  client: QueryClient,
  agentId: string,
  chatId: string,
  sessionId: string,
) {
  const infoKey = sessionQuery(sessionId).queryKey;
  if (client.getQueryData<SessionView>(infoKey)) return;
  const agentTopics = client.getQueryState<InfiniteData<AgentTopicsView>>([
    "agent-topics",
    agentId,
  ]);
  if (
    agentTopics?.data?.pages &&
    seedSessionInfoFromPages(
      client,
      infoKey,
      sessionId,
      agentTopics.data.pages,
      agentTopics.dataUpdatedAt,
    )
  ) {
    return;
  }
  const chat = client.getQueryState<InfiniteData<ChatView>>(["chat", chatId]);
  if (chat?.data?.pages) {
    seedSessionInfoFromPages(
      client,
      infoKey,
      sessionId,
      chat.data.pages,
      chat.dataUpdatedAt,
    );
  }
}

function seedSessionInfoFromAnyCache(
  client: QueryClient,
  sessionId: string,
  chatId?: string,
) {
  const infoKey = sessionQuery(sessionId).queryKey;
  if (client.getQueryData<SessionView>(infoKey)) return;
  if (chatId) {
    const chat = client.getQueryState<InfiniteData<ChatView>>(["chat", chatId]);
    if (
      chat?.data?.pages &&
      seedSessionInfoFromPages(
        client,
        infoKey,
        sessionId,
        chat.data.pages,
        chat.dataUpdatedAt,
      )
    ) {
      return;
    }
  }
  const overview = client.getQueryData<Overview>(["overview"]);
  const agentId = overview?.conversations.find(
    (c) => c.id === sessionId,
  )?.agentId;
  if (agentId) {
    const agentTopics = client.getQueryState<InfiniteData<AgentTopicsView>>([
      "agent-topics",
      agentId,
    ]);
    if (agentTopics?.data?.pages) {
      seedSessionInfoFromPages(
        client,
        infoKey,
        sessionId,
        agentTopics.data.pages,
        agentTopics.dataUpdatedAt,
      );
    }
  }
}

export function prefetchTopic(
  sessionId: string,
  chatId?: string,
  client: QueryClient = localQueryClient,
) {
  // Seed session info from already-loaded chat/agent-topics pages before
  // deciding whether /sessions/{id} needs a network round-trip.
  seedSessionInfoFromAnyCache(client, sessionId, chatId);
  // Prefetch history BEFORE sessionInfo so local includeSession=1 and remote
  // peerTransport both coalesce into 1 /runs RTT.
  const query = topicHistoryQuery(sessionId);
  if (shouldPrefetch(query.queryKey, client))
    void client.prefetchInfiniteQuery(query);
  // The info query owns its cache write, cancellation and legacy fallback.
  const info = sessionQuery(sessionId);
  const warmInherited = () => {
    if (!client.getQueryData(info.queryKey)?.session.handoffFrom) return;
    const inherited = inheritedRunsQuery(sessionId);
    if (shouldPrefetch(inherited.queryKey, client))
      void client.prefetchQuery(inherited);
  };
  if (shouldPrefetch(info.queryKey, client)) {
    void client.prefetchQuery(info).then(warmInherited);
  } else {
    warmInherited();
  }
  if (chatId) {
    const delegations = chatDelegationsQuery(chatId);
    if (shouldPrefetch(delegations.queryKey, client))
      void client.prefetchQuery(delegations);
  }
}

export function conversationIntent(
  conversation: Pick<Conversation, "id" | "chatId" | "kind" | "agentId">,
  client: QueryClient = localQueryClient,
) {
  const { id, chatId, kind, agentId } = conversation;
  const prefetch = () =>
    id ? prefetchTopic(id, chatId, client) : prefetchChat(chatId, client);
  const hoverDelayMs = getClientPeer(client) ? 100 : 30;
  return {
    onFocus: prefetch,
    onPointerDown(event: PointerEvent<HTMLElement>) {
      if (event.button !== 0) return;
      prefetch();
      // A local main-session preview also opens its companion Chat. Start
      // both reads on press, without adding traffic on hover or remote hosts.
      if (
        kind !== "main" ||
        client !== localQueryClient ||
        getClientPeer(client) ||
        !shouldPrefetch(chatQuery(chatId).queryKey, client)
      )
        return;
      const overview = client.getQueryData<Overview>(["overview"]);
      if (!overview) return;
      const main = preferredMainChat(overview, agentId);
      if (!main || main.id === chatId) prefetchChat(chatId, client);
    },
    onPointerEnter(event: PointerEvent<HTMLElement>) {
      if (event.pointerType === "touch") return;
      const row = event.currentTarget;
      // Skimming many rows should only warm the one the pointer settles on.
      window.setTimeout(() => {
        if (row.matches(":hover")) prefetch();
      }, hoverDelayMs);
    },
  };
}
