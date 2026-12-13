import { useCallback, type PointerEvent } from "react";
import {
  infiniteQueryOptions,
  queryOptions,
  useQuery,
} from "@tanstack/react-query";
import { api, fetchLocalOverview, queryClient } from "@/api/client";
import { MaxHistoryPageSize } from "@/api/hub.gen";
import type {
  AgentTopicsView,
  ChatDelegations,
  ChatView,
  ComparisonResult,
  Overview,
  SessionRuns,
  SessionView,
} from "@/api/types.gen";
import type { WorkspaceTab } from "@/components/workbench/useWorkspaces";
import { TOPIC_PREVIEW_RUN_LIMIT } from "./topicPreview";

export const initialHistoryPageSize = 12;
export const historyPageSize = MaxHistoryPageSize;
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

export function useChatActivity(chatId: string, enabled: boolean) {
  return useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    enabled,
    subscribed: enabled,
    select: useCallback(
      (overview: Overview) => ({
        agents: overview.agents,
        runs: overview.runs.filter((run) => run.chatId === chatId),
        // Comparison Topics can belong to other Chats. Each reply selects its own run's requests.
        requests: overview.requests,
      }),
      [chatId],
    ),
  });
}

export function useAgentChatsOverview(agentId: string, enabled: boolean) {
  return useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    enabled,
    subscribed: enabled,
    select: useCallback(
      (overview: Overview) => {
        const chats = overview.chats.filter((chat) => chat.agentId === agentId);
        const chatIds = new Set(chats.map((chat) => chat.id));
        return {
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
      },
      [agentId],
    ),
  });
}

export function useAgentLiveRuns(agentId: string, enabled: boolean) {
  return useQuery({
    queryKey: ["overview"],
    queryFn: fetchLocalOverview,
    staleTime: Infinity,
    enabled,
    subscribed: enabled,
    select: useCallback(
      (overview: Overview) =>
        overview.runs.filter((run) => run.agentId === agentId),
      [agentId],
    ),
  });
}

export function chatDelegationsQuery(chatId: string) {
  return queryOptions({
    queryKey: ["delegations", chatId],
    staleTime: 60_000,
    queryFn: ({ signal }) =>
      api<ChatDelegations>(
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
    queryFn: ({ signal }) =>
      api<ComparisonResult[]>(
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
    staleTime: 60_000,
    initialPageParam: firstCursor(anchor),
    queryFn: ({ pageParam, signal }) =>
      api<ChatView>(
        `/chats/${chatId}?${historyParams(pageParam, initialHistoryPageSize)}`,
        undefined,
        "GET",
        signal,
      ),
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
    initialPageParam: firstCursor(anchor),
    queryFn: ({ pageParam, signal }) =>
      api<AgentTopicsView>(
        `/agents/${encodeURIComponent(agentId)}/topics?${historyParams(pageParam, initialHistoryPageSize)}&includeMain=1`,
        undefined,
        "GET",
        signal,
      ),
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
    staleTime: 60_000,
    queryFn: ({ signal }) =>
      api<SessionView>(
        `/sessions/${sessionId}?toolOutput=lazy&steps=lazy`,
        undefined,
        "GET",
        signal,
      ),
  });
}

export function sessionRunsQuery(
  sessionId: string,
  firstPageSize = historyPageSize,
  anchor?: string,
) {
  const baseKey = ["session", sessionId, "runs", firstPageSize];
  return infiniteQueryOptions({
    queryKey: anchor ? [...baseKey, "around", anchor] : baseKey,
    staleTime: 60_000,
    initialPageParam: firstCursor(anchor),
    queryFn: ({ pageParam, signal }) =>
      api<SessionRuns>(
        `/sessions/${sessionId}/runs?${historyParams(pageParam, firstPageSize)}`,
        undefined,
        "GET",
        signal,
      ),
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
    queryFn: ({ signal }) =>
      api<SessionRuns>(
        `/sessions/${sessionId}/runs?before=0&limit=${TOPIC_PREVIEW_RUN_LIMIT}&toolOutput=lazy&steps=lazy`,
        undefined,
        "GET",
        signal,
      ),
  });
}

export function prefetchConversation(tab: WorkspaceTab) {
  if (tab.kind === "chats") {
    if (tab.chatMode === "all") {
      const agentId = tab.id.startsWith("chats:")
        ? tab.id.slice("chats:".length)
        : "";
      if (agentId) prefetchAgentTopics(agentId);
    }
    if (tab.chatId) prefetchChat(tab.chatId);
    if (tab.expandedTopicId) prefetchTopic(tab.expandedTopicId, tab.chatId);
  } else if (tab.kind === "chat") {
    prefetchChat(tab.id);
    if (tab.expandedTopicId) prefetchTopic(tab.expandedTopicId, tab.id);
  } else if (tab.kind === "topic") {
    prefetchTopic(tab.topic.sessionId, tab.topic.chatId);
  }
}

function shouldPrefetch(queryKey: readonly unknown[]) {
  const state = queryClient.getQueryState(queryKey);
  if (!state) return true;
  if (state.fetchStatus === "fetching") return false;
  return state.dataUpdatedAt === 0 || state.isInvalidated;
}

export function prefetchAgentTopics(agentId: string) {
  const query = agentTopicsQuery(agentId);
  if (shouldPrefetch(query.queryKey)) {
    void queryClient.prefetchInfiniteQuery(query);
  }
}

export function prefetchChat(chatId: string) {
  const query = chatQuery(chatId);
  if (shouldPrefetch(query.queryKey))
    void queryClient.prefetchInfiniteQuery(query);
  const delegations = chatDelegationsQuery(chatId);
  if (shouldPrefetch(delegations.queryKey))
    void queryClient.prefetchQuery(delegations);
}

export function prefetchTopic(sessionId: string, chatId?: string) {
  const info = sessionQuery(sessionId);
  if (shouldPrefetch(info.queryKey)) void queryClient.prefetchQuery(info);
  const query = topicHistoryQuery(sessionId);
  if (shouldPrefetch(query.queryKey))
    void queryClient.prefetchInfiniteQuery(query);
  if (chatId) {
    const delegations = chatDelegationsQuery(chatId);
    if (shouldPrefetch(delegations.queryKey))
      void queryClient.prefetchQuery(delegations);
  }
}

export function conversationIntent(chatId: string, topicId?: string) {
  const prefetch = () =>
    topicId ? prefetchTopic(topicId, chatId) : prefetchChat(chatId);
  return {
    onFocus: prefetch,
    onPointerDown(event: PointerEvent<HTMLElement>) {
      if (event.button === 0) prefetch();
    },
    onPointerEnter(event: PointerEvent<HTMLElement>) {
      if (event.pointerType === "touch") return;
      const row = event.currentTarget;
      // Skimming many rows should only warm the one the pointer settles on.
      window.setTimeout(() => {
        if (row.matches(":hover")) prefetch();
      }, 100);
    },
  };
}
