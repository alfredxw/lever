import type {
  Chat,
  Conversation,
  MessageMatch,
} from "../../api/types.gen.ts";
import {
  compareIsoTimestamps,
  conversationActivityAt,
  latestIsoTimestamp,
} from "../../features/agents/topicOrder.ts";
import type { WorkbenchOverview } from "./workbenchOverview.ts";

export type HostActivityIndex = {
  sessionActivity: Map<string, string>;
  chatActivity: Map<string, string>;
  agentActivity: Map<string, string>;
};

export type TimedSearchEntryKind = "message" | "topic" | "chat" | "agent";

const timedKindPriority: Record<TimedSearchEntryKind, number> = {
  message: 0,
  topic: 1,
  chat: 2,
  agent: 3,
};

function updateLatest(
  map: Map<string, string>,
  key: string,
  candidate?: string,
) {
  if (!candidate) return;
  const current = map.get(key);
  if (!current || compareIsoTimestamps(candidate, current) > 0) {
    map.set(key, candidate);
  }
}

/**
 * Computes chronological activity timestamps for sessions, chats, and agents
 * on a host consistently with AgentSidebar / RecentConversations:
 * - Sessions use latest(messageAt, finishedAt, active run createdAt), falling
 *   back to session/chat creation time.
 * - Chats cover both their own timestamps and all foreground conversations
 *   (main + topics) and active runs inside the chat.
 * - Agents start from createdAt (falling back to updatedAt if createdAt is
 *   absent) and advance from foreground conversation/chat/run activity, not
 *   from unrelated profile edits.
 */
export function buildHostActivityIndex(
  overview: WorkbenchOverview,
): HostActivityIndex {
  const sessionActivity = new Map<string, string>();
  const chatActivity = new Map<string, string>();
  const agentActivity = new Map<string, string>();

  const chatsById = new Map(overview.chats.map((chat) => [chat.id, chat]));
  const pendingSessions = new Set(
    overview.requests.map((request) => request.sessionId),
  );
  const activeRunSessions = new Set<string>();
  const sessionRunCreatedAt = new Map<string, string>();

  for (const run of overview.runs) {
    activeRunSessions.add(run.sessionId);
    updateLatest(sessionRunCreatedAt, run.sessionId, run.createdAt);
  }

  for (const agent of overview.agents) {
    updateLatest(agentActivity, agent.id, agent.createdAt || agent.updatedAt);
  }

  const backgroundChats = new Set<string>();
  const visibleChats = new Set<string>();

  for (const conversation of overview.conversations) {
    const chat = chatsById.get(conversation.chatId);
    const activity = latestIsoTimestamp(
      conversationActivityAt(conversation, chat),
      sessionRunCreatedAt.get(conversation.id),
    );
    updateLatest(sessionActivity, conversation.id, activity);

    const isQuietBackground =
      Boolean(conversation.backgroundOnly) &&
      !(conversation.pinnedAt ?? 0) &&
      !pendingSessions.has(conversation.id) &&
      !activeRunSessions.has(conversation.id);
    if (isQuietBackground) {
      backgroundChats.add(conversation.chatId);
      continue;
    }

    visibleChats.add(conversation.chatId);
    updateLatest(chatActivity, conversation.chatId, activity);
    updateLatest(agentActivity, conversation.agentId, activity);
  }

  for (const run of overview.runs) {
    updateLatest(sessionActivity, run.sessionId, run.createdAt);
    if (!run.quiet || pendingSessions.has(run.sessionId)) {
      visibleChats.add(run.chatId);
      updateLatest(chatActivity, run.chatId, run.createdAt);
      updateLatest(agentActivity, run.agentId, run.createdAt);
    }
  }

  for (const chat of overview.chats) {
    const ownTime = latestIsoTimestamp(chat.updatedAt, chat.createdAt);
    updateLatest(chatActivity, chat.id, ownTime);
    const isQuietNonUserChat =
      Boolean(chat.source) &&
      chat.source !== "user" &&
      backgroundChats.has(chat.id) &&
      !visibleChats.has(chat.id);
    if (!isQuietNonUserChat) {
      updateLatest(
        agentActivity,
        chat.agentId,
        chatActivity.get(chat.id) || ownTime,
      );
    }
  }

  return { sessionActivity, chatActivity, agentActivity };
}

/**
 * Compares two timestamped items in newest-first chronological order.
 * Items with valid timestamps always precede items without timestamps.
 */
export function compareNewestTimestamp(a?: string, b?: string): number {
  return compareIsoTimestamps(b, a);
}

export function sortByNewestTimestamp<T extends { timestamp?: string }>(
  items: readonly T[],
): T[] {
  return [...items].sort((a, b) =>
    compareNewestTimestamp(a.timestamp, b.timestamp),
  );
}

/**
 * Sorts message search hits newest-first across single or multiple hosts.
 * Supports an optional fallback timestamp resolver for legacy remote peers
 * that do not yet emit `createdAt` on MessageMatch.
 */
export function sortMessageMatchesNewestFirst<T extends MessageMatch>(
  matches: readonly T[],
  fallbackTimestamp?: (match: T) => string | undefined,
): T[] {
  return matches
    .map((match, index) => ({
      match,
      index,
      timestamp: match.createdAt || fallbackTimestamp?.(match) || "",
    }))
    .sort(
      (a, b) =>
        compareNewestTimestamp(a.timestamp, b.timestamp) || a.index - b.index,
    )
    .map((item) => item.match);
}

/**
 * Merges heterogeneous timestamped search results (messages, topics, chats,
 * agents) into a single newest-first list, breaking exact timestamp ties by
 * specificity (message > topic > chat > agent).
 */
export function mergeTimedSearchEntries<
  T extends { timestamp?: string },
>(
  groups: readonly { kind: TimedSearchEntryKind; entries: readonly T[] }[],
): T[] {
  const flat: {
    entry: T;
    kind: TimedSearchEntryKind;
    index: number;
  }[] = [];
  let index = 0;
  for (const group of groups) {
    for (const entry of group.entries) {
      flat.push({ entry, kind: group.kind, index: index++ });
    }
  }
  flat.sort(
    (a, b) =>
      compareNewestTimestamp(a.entry.timestamp, b.entry.timestamp) ||
      timedKindPriority[a.kind] - timedKindPriority[b.kind] ||
      a.index - b.index,
  );
  return flat.map((item) => item.entry);
}

export function conversationTimestamp(
  conversation: Pick<
    Conversation,
    "id" | "createdAt" | "messageAt" | "finishedAt"
  >,
  sessionActivity: ReadonlyMap<string, string>,
  chat?: Pick<Chat, "createdAt" | "updatedAt">,
): string {
  return (
    sessionActivity.get(conversation.id) ||
    conversationActivityAt(conversation, chat)
  );
}
