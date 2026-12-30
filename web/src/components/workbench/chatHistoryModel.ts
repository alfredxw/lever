import type {
  Chat,
  Conversation,
  DelegationSettings,
  Request,
  Session,
} from "../../api/types.gen.ts";
import { effectiveDelegationVisibility } from "../../features/agents/delegationPolicyModel.ts";
import {
  conversationDraftKey,
  hasConversationDraft,
  draftUpdatedAtIso,
} from "../../features/chat/composerDraft.ts";

export type ChatSourceGroup =
  | "user"
  | "channel"
  | "automation"
  | "task"
  | "delegation";

export type ChatSourceFilter = "all" | ChatSourceGroup;

export type ChatSourceBadge =
  | "user"
  | "larkx"
  | "feishu"
  | "telegram"
  | "slack"
  | "discord"
  | "channel"
  | "automation"
  | "task"
  | "delegation"
  | "comparison";

export type ChatHistoryStatus =
  | "waiting_user"
  | "waiting_blocked"
  | "unknown"
  | "running"
  | "waiting"
  | "paused";

export type ChatHistoryTabState = "active" | "open" | "closed";

export type ChatHistoryTriggerAlert = "attention" | "running" | "unread";

export type ChatHistoryRun = {
  chatId: string;
  sessionId: string;
  status: string;
  waiting?: boolean;
  waitingBlocked?: boolean;
  backgroundWaiting?: boolean;
  backgroundQuiet?: boolean;
  quiet?: boolean;
  localDelegation?: boolean;
};

export type ChatHistoryOverview = {
  chats: readonly Chat[];
  conversations: readonly Conversation[];
  runs: readonly ChatHistoryRun[];
  requests: readonly Pick<Request, "chatId" | "sessionId">[];
  delegationSettings?: Pick<DelegationSettings, "visibility">;
};

export type ChatHistoryEntry = {
  chat: Chat;
  title: string;
  sourceGroup: ChatSourceGroup;
  sourceBadge: ChatSourceBadge;
  sourceLabel: string;
  preview: string;
  topicCount: number;
  activeTopicCount: number;
  topicTitles: string[];
  lastActivityAt: string;
  lastActivityMs: number;
  status?: ChatHistoryStatus;
  unread: boolean;
  hasDraft?: boolean;
  quiet: boolean;
  tabState: ChatHistoryTabState;
};

export type ChatSourceFilterSummary = {
  id: ChatSourceFilter;
  count: number;
};

const sourceGroupOrder: readonly ChatSourceGroup[] = [
  "user",
  "channel",
  "automation",
  "task",
  "delegation",
];

const workingStatuses = new Set(["starting", "running", "cancelling"]);

function parseTime(timestamp?: string): number {
  if (!timestamp) return 0;
  const parsed = Date.parse(timestamp);
  return Number.isFinite(parsed) ? parsed : 0;
}

export function classifyChannelBadge(channel?: string): ChatSourceBadge {
  const value = channel?.toLowerCase() ?? "";
  if (value.includes("larkx")) return "larkx";
  if (value === "feishu" || value === "lever.feishu") return "feishu";
  if (value === "telegram" || value === "lever.telegram") return "telegram";
  if (value === "slack" || value === "lever.slack") return "slack";
  if (value === "discord" || value === "lever.discord") return "discord";
  return "channel";
}

export function classifyChatSource(chat: Pick<Chat, "source" | "channel">): {
  group: ChatSourceGroup;
  badge: ChatSourceBadge;
} {
  switch (chat.source) {
    case "channel":
      return { group: "channel", badge: classifyChannelBadge(chat.channel) };
    case "automation":
      return { group: "automation", badge: "automation" };
    case "works":
    case "workItem":
    case "task":
    case "note":
    case "taskSource":
    case "triage":
      return { group: "task", badge: "task" };
    case "delegation":
      return { group: "delegation", badge: "delegation" };
    case "comparison":
      return { group: "user", badge: "comparison" };
    default:
      return { group: "user", badge: "user" };
  }
}

export function classifySessionSource(
  session?: Pick<
    Partial<Session & Conversation>,
    | "source"
    | "channel"
    | "automationId"
    | "taskId"
    | "comparison"
    | "delegatedFrom"
    | "delegationSender"
  >,
  chat?: Pick<Chat, "source" | "channel">,
): {
  group: ChatSourceGroup;
  badge: ChatSourceBadge;
} {
  if (session?.channel?.channel) {
    return {
      group: "channel",
      badge: classifyChannelBadge(session.channel.channel),
    };
  }
  switch (session?.source) {
    case "channel":
      return {
        group: "channel",
        badge: classifyChannelBadge(session.channel?.channel ?? chat?.channel),
      };
    case "automation":
      return { group: "automation", badge: "automation" };
    case "works":
    case "workItem":
    case "task":
    case "note":
    case "taskSource":
    case "triage":
      return { group: "task", badge: "task" };
    case "delegation":
      return { group: "delegation", badge: "delegation" };
    case "comparison":
      return { group: "user", badge: "comparison" };
  }
  if (session?.automationId) {
    return { group: "automation", badge: "automation" };
  }
  if (session?.taskId) {
    return { group: "task", badge: "task" };
  }
  if (session?.comparison) {
    return { group: "user", badge: "comparison" };
  }
  if (session?.delegatedFrom || session?.delegationSender) {
    return { group: "delegation", badge: "delegation" };
  }
  return chat
    ? classifyChatSource(chat)
    : { group: "user", badge: "user" };
}

/**
 * Prefer the Agent's most recent normal user Chat when no remembered tab exists,
 * so background automations or external channel turns do not hijack the default
 * entry point for an Agent.
 */
export function preferredAgentChat<
  T extends Pick<Chat, "id" | "agentId" | "source">,
>(chats: readonly T[], agentId: string): T | undefined {
  let fallback: T | undefined;
  for (const chat of chats) {
    if (chat.agentId !== agentId) continue;
    if (!chat.source || chat.source === "user") return chat;
    fallback ??= chat;
  }
  return fallback;
}

// Keep the continuous conversation even when a newer Chat only has topics.
// Never route a direct message to a channel, task or automation by default.
export function preferredMainChat(
  overview: Pick<ChatHistoryOverview, "chats" | "conversations">,
  agentId: string,
): Chat | undefined {
  return preferredMainChats(overview, agentId).get(agentId);
}

// One pass for the whole directory. Equal priorities keep the original order.
export function preferredMainChats(
  overview: Pick<ChatHistoryOverview, "chats" | "conversations">,
  onlyAgentId?: string,
): Map<string, Chat> {
  const mainIds = new Map<string, Set<string>>();
  for (const session of overview.conversations) {
    if (
      (onlyAgentId !== undefined && session.agentId !== onlyAgentId) ||
      session.kind !== "main" ||
      session.backgroundOnly
    ) continue;
    const ids = mainIds.get(session.agentId);
    if (ids) ids.add(session.chatId);
    else mainIds.set(session.agentId, new Set([session.chatId]));
  }
  const result = new Map<string, Chat>();
  for (const chat of overview.chats) {
    if (
      (onlyAgentId !== undefined && chat.agentId !== onlyAgentId) ||
      (chat.source && chat.source !== "user") ||
      chat.channel || chat.taskId || chat.noteId || chat.taskSourceId || chat.sharedScope
    ) continue;
    const prev = result.get(chat.agentId);
    if (prev) {
      const ids = mainIds.get(chat.agentId);
      if (Boolean(chat.localOnly) !== Boolean(prev.localOnly)) {
        if (chat.localOnly) continue;
      } else if (ids?.has(chat.id) !== ids?.has(prev.id)) {
        if (!ids?.has(chat.id)) continue;
      } else if (
        Math.max(parseTime(chat.updatedAt), parseTime(chat.createdAt)) <=
        Math.max(parseTime(prev.updatedAt), parseTime(prev.createdAt))
      ) continue;
    }
    result.set(chat.agentId, chat);
  }
  return result;
}

export const preferredMasterChat = preferredMainChat;

function aggregateStatus(
  runs: readonly ChatHistoryRun[],
  hasPendingRequest: boolean,
  showRunningDelegations: boolean,
): ChatHistoryStatus | undefined {
  if (hasPendingRequest) return "waiting_user";
  let best: ChatHistoryStatus | undefined;
  const rank = (status: ChatHistoryStatus) => {
    switch (status) {
      case "waiting_user":
        return 6;
      case "waiting_blocked":
        return 5;
      case "unknown":
        return 4;
      case "running":
        return 3;
      case "waiting":
        return 2;
      case "paused":
        return 1;
    }
  };
  const consider = (status: ChatHistoryStatus) => {
    if (!best || rank(status) > rank(best)) best = status;
  };
  for (const run of runs) {
    if (run.status === "waiting_user") {
      consider("waiting_user");
    } else if (run.status === "unknown") {
      consider("unknown");
    } else if (run.quiet) {
      if (
        showRunningDelegations &&
        run.localDelegation &&
        workingStatuses.has(run.status)
      ) {
        consider("running");
      }
      continue;
    } else if (run.waiting) {
      consider(run.waitingBlocked ? "waiting_blocked" : "waiting");
    } else if (workingStatuses.has(run.status)) {
      consider("running");
    } else if (run.status === "paused") {
      consider("paused");
    }
  }
  return best;
}

function isUnread(
  conversation: Conversation,
  readCursors: Record<string, number>,
) {
  return (
    !conversation.backgroundOnly &&
    conversation.unreadSequence >
      Math.max(
        readCursors[conversation.id] ?? 0,
        conversation.readSequence ?? 0,
      )
  );
}

export type MasterChatStatus =
  | ChatHistoryStatus
  | "background"
  | "background_quiet"
  | "queued"
  | "unread";

function refineRunningStatus(
  status: ChatHistoryStatus | undefined,
  runs: readonly ChatHistoryRun[],
): MasterChatStatus | undefined {
  if (status !== "running") return status;
  const activeRuns = runs.filter(
    (run) => !run.quiet && workingStatuses.has(run.status),
  );
  if (
    activeRuns.length > 0 &&
    activeRuns.every((run) => Boolean(run.backgroundWaiting))
  ) {
    return activeRuns.some((run) => Boolean(run.backgroundQuiet))
      ? "background_quiet"
      : "background";
  }
  return status;
}

export function masterMainThreadStatus(
  overview: ChatHistoryOverview,
  chatId: string,
  readCursors: Record<string, number>,
): MasterChatStatus | undefined {
  const main = overview.conversations.find(
    (item) => item.chatId === chatId && item.kind === "main",
  );
  if (!main) return undefined;
  const mainRuns = overview.runs.filter(
    (run) => run.chatId === chatId && run.sessionId === main.id,
  );
  const mainRequests = overview.requests.filter(
    (req) => req.chatId === chatId && req.sessionId === main.id,
  );
  const status = refineRunningStatus(
    aggregateStatus(mainRuns, mainRequests.length > 0, false),
    mainRuns,
  );
  if (status) return status;
  if (mainRuns.some((run) => !run.quiet && run.status === "queued")) {
    return "queued";
  }
  if (isUnread(main, readCursors)) return "unread";
  return undefined;
}

export function masterChatStatus(
  overview: ChatHistoryOverview,
  chatId: string,
  readCursors: Record<string, number>,
): MasterChatStatus | undefined {
  const sessions = overview.conversations.filter(
    (item) => item.chatId === chatId,
  );
  const main = sessions.find((item) => item.kind === "main");
  const runs = overview.runs.filter((run) => run.chatId === chatId);
  const requests = overview.requests.filter((req) => req.chatId === chatId);
  const showDelegations =
    effectiveDelegationVisibility(overview.delegationSettings) === "running";

  // A Topic waiting for input must not mask an ongoing reply in the main thread.
  if (main) {
    const mainRuns = runs.filter((run) => run.sessionId === main.id);
    const status = refineRunningStatus(
      aggregateStatus(
        mainRuns,
        requests.some((req) => req.sessionId === main.id),
        showDelegations,
      ),
      mainRuns,
    );
    if (status) return status;
  }
  const status = refineRunningStatus(
    aggregateStatus(runs, requests.length > 0, showDelegations),
    runs,
  );
  if (status) return status;
  if (runs.some((run) => !run.quiet && run.status === "queued"))
    return "queued";
  if (sessions.some((item) => isUnread(item, readCursors))) return "unread";
}

export function buildChatHistory({
  agentId,
  overview,
  readCursors,
  clearedCursors,
  draftActivity,
  openTabIds,
  activeTabId,
  titleOf,
  sourceLabelOf,
}: {
  agentId: string;
  overview?: ChatHistoryOverview;
  readCursors: Record<string, number>;
  clearedCursors?: Record<string, number>;
  draftActivity?: ReadonlyMap<string, number>;
  openTabIds: ReadonlySet<string>;
  activeTabId?: string;
  titleOf: (chat: Chat) => string;
  sourceLabelOf: (badge: ChatSourceBadge) => string;
}): {
  entries: ChatHistoryEntry[];
  sourceFilters: ChatSourceFilterSummary[];
  triggerAlert?: ChatHistoryTriggerAlert;
} {
  if (!overview) {
    return { entries: [], sourceFilters: [] };
  }

  const conversationsByChat = new Map<string, Conversation[]>();
  for (const conversation of overview.conversations) {
    if (conversation.agentId !== agentId) continue;
    const list = conversationsByChat.get(conversation.chatId);
    if (list) list.push(conversation);
    else conversationsByChat.set(conversation.chatId, [conversation]);
  }

  const runsByChat = new Map<string, ChatHistoryRun[]>();
  const runsBySession = new Map<string, ChatHistoryRun[]>();
  for (const run of overview.runs) {
    const byChat = runsByChat.get(run.chatId);
    if (byChat) byChat.push(run);
    else runsByChat.set(run.chatId, [run]);
    const bySession = runsBySession.get(run.sessionId);
    if (bySession) bySession.push(run);
    else runsBySession.set(run.sessionId, [run]);
  }

  const pendingChats = new Set(overview.requests.map((req) => req.chatId));
  const pendingSessions = new Set(overview.requests.map((req) => req.sessionId));
  const showRunningDelegations =
    effectiveDelegationVisibility(overview.delegationSettings) === "running";

  const entries: ChatHistoryEntry[] = [];
  for (const chat of overview.chats) {
    if (chat.agentId !== agentId) continue;
    const conversations = conversationsByChat.get(chat.id) ?? [];
    const runs = runsByChat.get(chat.id) ?? [];
    const { group, badge } = classifyChatSource(chat);
    const title = titleOf(chat);
    const sourceLabel = sourceLabelOf(badge);
    const status = aggregateStatus(
      runs,
      pendingChats.has(chat.id),
      showRunningDelegations,
    );
    const tabState: ChatHistoryTabState =
      activeTabId === chat.id
        ? "active"
        : openTabIds.has(chat.id)
          ? "open"
          : "closed";

    let lastActivityAt = chat.updatedAt || chat.createdAt;
    let lastActivityMs = Math.max(
      parseTime(chat.updatedAt),
      parseTime(chat.createdAt),
    );
    let hasDraft = Boolean(draftActivity?.has(chat.id));
    const chatDraftMs = draftActivity?.get(chat.id) ?? 0;
    const chatDraftIso = draftUpdatedAtIso(chatDraftMs);
    if (chatDraftIso && chatDraftMs > lastActivityMs) {
      lastActivityMs = chatDraftMs;
      lastActivityAt = chatDraftIso;
    }
    let preview = "";
    let previewMs = -1;
    let topicCount = 0;
    let activeTopicCount = 0;
    const topicTitles: string[] = [];
    let unread = false;

    for (const conversation of conversations) {
      const conversationHasDraft = hasConversationDraft(
        draftActivity,
        conversation,
      );
      if (conversationHasDraft) hasDraft = true;
      const conversationDraftMs = conversationHasDraft
        ? Math.max(
            draftActivity?.get(conversation.id) ?? 0,
            draftActivity?.get(conversationDraftKey(conversation)) ?? 0,
          )
        : 0;
      const conversationDraftIso = draftUpdatedAtIso(conversationDraftMs);
      const conversationUnread = isUnread(conversation, readCursors);
      if (conversationUnread) {
        unread = true;
      }
      if (conversation.kind === "topic") {
        topicCount += 1;
        if (conversation.title) topicTitles.push(conversation.title);
        if (!conversation.backgroundOnly || conversationHasDraft) {
          const sessionRuns = runsBySession.get(conversation.id) ?? [];
          const hasActiveRun =
            sessionRuns.some(
              (run) =>
                !run.quiet &&
                run.status !== "queued" &&
                run.status !== "paused",
            ) || sessionRuns.some((run) => !run.quiet && run.waiting);
          const hasPending = pendingSessions.has(conversation.id);
          const clearedSeq =
            clearedCursors !== undefined
              ? (clearedCursors[conversation.id] ?? 0)
              : (conversation.clearedSequence ?? 0);
          const isTopicCleared =
            !conversationUnread &&
            !hasActiveRun &&
            !hasPending &&
            !conversationHasDraft &&
            clearedSeq > 0 &&
            conversation.unreadSequence <= clearedSeq;
          if (!isTopicCleared) {
            activeTopicCount += 1;
          }
        }
      }
      const messageMs = parseTime(conversation.messageAt);
      const finishedMs = parseTime(conversation.finishedAt);
      const itemMs = Math.max(messageMs, finishedMs, conversationDraftMs);
      if (itemMs > lastActivityMs) {
        lastActivityMs = itemMs;
        lastActivityAt =
          conversationDraftIso && conversationDraftMs >= Math.max(messageMs, finishedMs)
            ? conversationDraftIso
            : finishedMs >= messageMs && conversation.finishedAt
              ? conversation.finishedAt
              : conversation.messageAt;
      }
      const candidatePreview = conversation.preview.trim();
      if (candidatePreview && itemMs >= previewMs) {
        previewMs = itemMs;
        preview = candidatePreview;
      }
    }

    const isBackgroundOnly =
      Boolean(chat.source) &&
      chat.source !== "user" &&
      conversations.length > 0 &&
      conversations.every((conversation) => conversation.backgroundOnly);
    // Keep currently open, drafted, attention-needing, or running-visible delegation chats visible even if their runs were quiet.
    const quiet =
      isBackgroundOnly &&
      !hasDraft &&
      tabState === "closed" &&
      status !== "waiting_user" &&
      status !== "unknown" &&
      !(
        showRunningDelegations &&
        chat.source === "delegation" &&
        status === "running"
      );

    entries.push({
      chat,
      title,
      sourceGroup: group,
      sourceBadge: badge,
      sourceLabel,
      preview: preview === title ? "" : preview,
      topicCount,
      activeTopicCount,
      topicTitles,
      lastActivityAt,
      lastActivityMs,
      status,
      unread,
      hasDraft,
      quiet,
      tabState,
    });
  }

  entries.sort((a, b) => {
    const aHasActive = a.activeTopicCount > 0 || a.hasDraft ? 1 : 0;
    const bHasActive = b.activeTopicCount > 0 || b.hasDraft ? 1 : 0;
    if (aHasActive !== bHasActive) {
      return bHasActive - aHasActive;
    }
    return (
      b.lastActivityMs - a.lastActivityMs || a.chat.id.localeCompare(b.chat.id)
    );
  });

  const visibleEntries = entries.filter((entry) => !entry.quiet);
  const groupCounts = new Map<ChatSourceGroup, number>();
  for (const entry of visibleEntries) {
    groupCounts.set(
      entry.sourceGroup,
      (groupCounts.get(entry.sourceGroup) ?? 0) + 1,
    );
  }
  const sourceFilters: ChatSourceFilterSummary[] =
    groupCounts.size >= 2
      ? [
          { id: "all", count: visibleEntries.length },
          ...sourceGroupOrder.flatMap((id) => {
            const count = groupCounts.get(id) ?? 0;
            return count > 0 ? [{ id, count }] : [];
          }),
        ]
      : [];

  let triggerAlert: ChatHistoryTriggerAlert | undefined;
  for (const entry of visibleEntries) {
    if (entry.tabState !== "closed") continue;
    if (
      entry.status === "waiting_user" ||
      entry.status === "waiting_blocked" ||
      entry.status === "unknown"
    ) {
      triggerAlert = "attention";
      break;
    }
    if (entry.status === "running" || entry.status === "waiting") {
      triggerAlert = "running";
    } else if (entry.unread && !triggerAlert) {
      triggerAlert = "unread";
    }
  }

  return { entries, sourceFilters, triggerAlert };
}

export function filterChatHistory({
  entries,
  filter,
  query,
  showQuiet,
}: {
  entries: readonly ChatHistoryEntry[];
  filter: ChatSourceFilter;
  query: string;
  showQuiet: boolean;
}): {
  entries: ChatHistoryEntry[];
  hiddenQuietCount: number;
} {
  const term = query.trim().toLowerCase();
  const quietEntries = entries.filter((entry) => entry.quiet);
  const hiddenQuietCount = !term && !showQuiet ? quietEntries.length : 0;

  const filtered = entries.filter((entry) => {
    if (entry.quiet && !showQuiet && !term) return false;
    if (filter !== "all" && entry.sourceGroup !== filter) return false;
    if (!term) return true;
    return (
      entry.title.toLowerCase().includes(term) ||
      entry.preview.toLowerCase().includes(term) ||
      entry.sourceLabel.toLowerCase().includes(term) ||
      entry.topicTitles.some((title) => title.toLowerCase().includes(term))
    );
  });

  return { entries: filtered, hiddenQuietCount };
}
