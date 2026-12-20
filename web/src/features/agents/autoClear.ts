import type { Chat, Conversation } from "../../api/types.gen.ts";

export const MINUTE_MS = 60 * 1000;
export const HOUR_MS = 60 * MINUTE_MS;
export const DAY_MS = 24 * HOUR_MS;

export const sidebarAutoClearDaysOptions = [1, 3, 7, 14] as const;
export type SidebarAutoClearDaysOption =
  (typeof sidebarAutoClearDaysOptions)[number];
export type SidebarAutoClearDays = SidebarAutoClearDaysOption | null;

export const sidebarAutoClearMinuteOptions = [
  10,
  1440,
  4320,
  10080,
  20160,
] as const;
export type SidebarAutoClearMinutesOption =
  (typeof sidebarAutoClearMinuteOptions)[number];
export type SidebarAutoClearMinutes = SidebarAutoClearMinutesOption | null;

export const sidebarAutoClearNoticeHourOptions = [6, 12, 24, 48, 72] as const;
export type SidebarAutoClearNoticeHoursOption =
  (typeof sidebarAutoClearNoticeHourOptions)[number];
export type SidebarAutoClearNoticeHours =
  | SidebarAutoClearNoticeHoursOption
  | null;

export const sidebarAutoClearNoticeMinuteOptions = [
  3,
  360,
  720,
  1440,
  2880,
  4320,
] as const;
export type SidebarAutoClearNoticeMinutesOption =
  (typeof sidebarAutoClearNoticeMinuteOptions)[number];
export type SidebarAutoClearNoticeMinutes =
  | SidebarAutoClearNoticeMinutesOption
  | null;

export const defaultSidebarAutoClearDays: SidebarAutoClearDays = null;
export const defaultSidebarAutoClearNoticeHours: SidebarAutoClearNoticeHours = 24;
export const defaultSidebarAutoClearMinutes: SidebarAutoClearMinutes = null;
export const defaultSidebarAutoClearNoticeMinutes: SidebarAutoClearNoticeMinutes = 1440;

export function isSidebarAutoClearDays(
  value: unknown,
): value is SidebarAutoClearDaysOption {
  return (
    typeof value === "number" &&
    (sidebarAutoClearDaysOptions as readonly number[]).includes(value)
  );
}

export function isSidebarAutoClearMinutes(
  value: unknown,
): value is SidebarAutoClearMinutesOption {
  return (
    typeof value === "number" &&
    (sidebarAutoClearMinuteOptions as readonly number[]).includes(value)
  );
}

export function isSidebarAutoClearNoticeHours(
  value: unknown,
): value is SidebarAutoClearNoticeHoursOption {
  return (
    typeof value === "number" &&
    (sidebarAutoClearNoticeHourOptions as readonly number[]).includes(value)
  );
}

export function isSidebarAutoClearNoticeMinutes(
  value: unknown,
): value is SidebarAutoClearNoticeMinutesOption {
  return (
    typeof value === "number" &&
    (sidebarAutoClearNoticeMinuteOptions as readonly number[]).includes(value)
  );
}

export function noticeMinuteOptionsForMinutes(
  minutes: SidebarAutoClearMinutesOption,
): readonly SidebarAutoClearNoticeMinutes[] {
  if (minutes === 10) return [null, 3];
  if (minutes === 1440) return [null, 360, 720];
  return [
    null,
    ...([1440, 2880, 4320] as const).filter((lead) => lead < minutes),
  ];
}

export function resolveAutoClearNoticeMinutes(
  minutes: SidebarAutoClearMinutes,
  preferred: SidebarAutoClearNoticeMinutes,
): SidebarAutoClearNoticeMinutes {
  if (minutes === null || preferred === null) return null;
  const valid = noticeMinuteOptionsForMinutes(minutes).filter(
    (lead): lead is SidebarAutoClearNoticeMinutesOption => lead !== null,
  );
  if (!valid.length) return null;
  if (valid.includes(preferred)) return preferred;
  if (preferred > valid[valid.length - 1]) {
    return minutes <= 1440 ? valid[0] : valid[valid.length - 1];
  }
  return valid[0];
}

/**
 * Valid lead-time options for the pre-clear subtle hint given an auto-clear
 * threshold in days. Every positive option is strictly shorter than `days * 24h`.
 */
export function noticeHourOptionsForDays(
  days: SidebarAutoClearDaysOption,
): readonly SidebarAutoClearNoticeHours[] {
  if (days === 1) return [null, 6, 12];
  const dayHours = days * 24;
  return [
    null,
    ...([24, 48, 72] as const).filter((hours) => hours < dayHours),
  ];
}

/**
 * Resolve the effective notice window in hours for a given `days` threshold,
 * clamping incompatible lead times to a sensible valid option while preserving
 * an explicit `null` (disabled notice).
 */
export function resolveAutoClearNoticeHours(
  days: SidebarAutoClearDays,
  preferred: SidebarAutoClearNoticeHours,
): SidebarAutoClearNoticeHours {
  if (days === null || preferred === null) return null;
  const valid = noticeHourOptionsForDays(days).filter(
    (hours): hours is SidebarAutoClearNoticeHoursOption => hours !== null,
  );
  if (!valid.length) return null;
  if (valid.includes(preferred)) return preferred;
  if (preferred > valid[valid.length - 1]) {
    // Switching from multi-day defaults (e.g. 24h) down to 1d picks a gentle 6h notice.
    return days === 1 ? valid[0] : valid[valid.length - 1];
  }
  return valid[0];
}

function parseIsoMs(timestamp?: string): number {
  if (!timestamp) return 0;
  const ms = Date.parse(timestamp);
  return Number.isFinite(ms) && ms > 0 ? ms : 0;
}

/**
 * Compute the rolling inactivity baseline (epoch ms) for a conversation.
 * Uses only this session's own timestamps plus local interaction touches
 * (read, view, tab close, restore, unpin). Falls back to Chat timestamps only
 * when the session carries none of its own, so sibling Topic activity in the
 * same Chat never extends an unrelated Topic's idle clock.
 */
export function conversationAutoClearBaseMs(
  conversation: Pick<Conversation, "createdAt" | "messageAt" | "finishedAt" | "readAt">,
  chat?: Pick<Chat, "createdAt" | "updatedAt">,
  touchedAtMs?: number,
): number {
  const sessionActivityMs = Math.max(
    parseIsoMs(conversation.finishedAt),
    parseIsoMs(conversation.messageAt),
    typeof conversation.readAt === "number" &&
      Number.isFinite(conversation.readAt) &&
      conversation.readAt > 0
      ? conversation.readAt
      : 0,
  );
  const fallbackMs =
    sessionActivityMs > 0
      ? sessionActivityMs
      : parseIsoMs(conversation.createdAt) ||
        parseIsoMs(chat?.updatedAt) ||
        parseIsoMs(chat?.createdAt);
  const touched =
    typeof touchedAtMs === "number" &&
    Number.isFinite(touchedAtMs) &&
    touchedAtMs > 0
      ? touchedAtMs
      : 0;
  return Math.max(fallbackMs, touched);
}

export type OpenTabDescriptor =
  | { kind: "topic"; topic: { sessionId: string } }
  | {
      kind: "chats";
      id: string;
      chatMode?: string;
      chatId?: string;
      expandedTopicId?: string;
    }
  | { kind: "chat"; id: string; expandedTopicId?: string }
  | { kind: string; id?: string };

/**
 * Collect all session IDs currently open in any Agent workspace tab (main Chats,
 * standalone Topic tabs, inline expanded Topics) plus the active session.
 */
export function collectOpenSessionIds(
  workspaces: Record<string, { tabs: readonly OpenTabDescriptor[] }>,
  conversations: readonly Pick<Conversation, "id" | "chatId" | "kind">[],
  selectedSessionId?: string,
): Set<string> {
  const open = new Set<string>();
  if (selectedSessionId) open.add(selectedSessionId);

  const openChatIds = new Set<string>();
  for (const ws of Object.values(workspaces)) {
    for (const tab of ws.tabs) {
      if (tab.kind === "topic" && "topic" in tab && tab.topic?.sessionId) {
        open.add(tab.topic.sessionId);
      } else if (tab.kind === "chats") {
        if (
          "chatId" in tab &&
          tab.chatId &&
          tab.chatMode !== "all" &&
          tab.chatMode !== "draft"
        ) {
          openChatIds.add(tab.chatId);
        }
        if ("expandedTopicId" in tab && tab.expandedTopicId) {
          open.add(tab.expandedTopicId);
        }
      } else if (tab.kind === "chat" && tab.id) {
        openChatIds.add(tab.id);
        if ("expandedTopicId" in tab && tab.expandedTopicId) {
          open.add(tab.expandedTopicId);
        }
      }
    }
  }

  if (openChatIds.size > 0) {
    for (const conversation of conversations) {
      if (conversation.kind === "main" && openChatIds.has(conversation.chatId)) {
        open.add(conversation.id);
      }
    }
  }
  return open;
}

/**
 * Returns whether a conversation carries visible foreground sidebar activity,
 * including standalone Topics created with an opening brief or source turn
 * (`unreadSequence === 0` with a creation `messageAt` timestamp).
 */
export function hasSidebarActivity(
  conversation: Pick<
    Conversation,
    "unreadSequence" | "messageAt" | "backgroundOnly"
  >,
): boolean {
  if (conversation.backgroundOnly) return false;
  return conversation.unreadSequence > 0 || Boolean(conversation.messageAt);
}

/**
 * Matches backend `MarkSessionsCleared` and mobile `isSessionCleared`:
 * cleared cursors have a floor of `1` so idle `unreadSequence === 0` sessions
 * remain distinguishable from explicitly cleared sessions.
 */
export function isConversationCleared(
  conversation: Pick<Conversation, "unreadSequence">,
  clearedSequence?: number,
): boolean {
  const cleared = clearedSequence ?? 0;
  return cleared > 0 && conversation.unreadSequence <= cleared;
}

export type AutoClearCandidate = {
  id: string;
  unreadSequence: number;
  clearedSequence: number;
  hasForegroundActivity?: boolean;
  unread: boolean;
  hasActiveOrWaitingRun: boolean;
  hasPausedOrQueuedRun: boolean;
  pending: boolean;
  hasProtectedAttention?: boolean;
  hasDraft: boolean;
  hasActiveWatch?: boolean;
  pinned: boolean;
  openInTab: boolean;
  lastActiveAtMs: number;
};

export type AutoClearPhase = "protected" | "active" | "warning" | "due";

export type AutoClearEvaluation = {
  phase: AutoClearPhase;
  remainingMs?: number;
  dueAtMs?: number;
};

export function evaluateAutoClear(
  candidate: AutoClearCandidate,
  options: {
    autoClearDays?: SidebarAutoClearDays;
    noticeHours?: SidebarAutoClearNoticeHours;
    autoClearMinutes?: SidebarAutoClearMinutes;
    noticeMinutes?: SidebarAutoClearNoticeMinutes;
    nowMs: number;
  },
): AutoClearEvaluation {
  const { nowMs } = options;
  const effectiveMinutes: SidebarAutoClearMinutes =
    options.autoClearMinutes !== undefined
      ? options.autoClearMinutes
      : options.autoClearDays !== undefined && options.autoClearDays !== null
        ? ((options.autoClearDays * 1440) as SidebarAutoClearMinutesOption)
        : null;
  if (effectiveMinutes === null || effectiveMinutes <= 0) {
    return { phase: "protected" };
  }

  // Only sessions visible in the active activity list that are fully idle, read,
  // unpinned, draft-free, not paused/queued, without protected decision/failure
  // cards, and closed in tabs can auto-clear.
  const hasActivity =
    candidate.hasForegroundActivity ?? candidate.unreadSequence > 0;
  const alreadyClearedOrInactive =
    !hasActivity ||
    isConversationCleared(candidate, candidate.clearedSequence);
  if (
    alreadyClearedOrInactive ||
    candidate.unread ||
    candidate.hasActiveOrWaitingRun ||
    candidate.hasPausedOrQueuedRun ||
    candidate.pending ||
    candidate.hasProtectedAttention ||
    candidate.hasDraft ||
    candidate.hasActiveWatch ||
    candidate.pinned ||
    candidate.openInTab ||
    candidate.lastActiveAtMs <= 0
  ) {
    return { phase: "protected" };
  }

  const clearMs = effectiveMinutes * MINUTE_MS;
  const dueAtMs = candidate.lastActiveAtMs + clearMs;
  const remainingMs = Math.max(0, dueAtMs - nowMs);
  if (remainingMs <= 0) {
    return { phase: "due", remainingMs: 0, dueAtMs };
  }

  const preferredNoticeMinutes: SidebarAutoClearNoticeMinutes =
    options.noticeMinutes !== undefined
      ? options.noticeMinutes
      : options.noticeHours !== undefined && options.noticeHours !== null
        ? ((options.noticeHours * 60) as SidebarAutoClearNoticeMinutesOption)
        : null;
  const effectiveNoticeMinutes = resolveAutoClearNoticeMinutes(
    effectiveMinutes,
    preferredNoticeMinutes,
  );
  if (effectiveNoticeMinutes !== null) {
    const noticeMs = effectiveNoticeMinutes * MINUTE_MS;
    if (remainingMs <= noticeMs) {
      return { phase: "warning", remainingMs, dueAtMs };
    }
  }

  return { phase: "active", remainingMs, dueAtMs };
}

export type AutoClearRemainingDisplay =
  | { unit: "soon" }
  | { unit: "hours"; count: number }
  | { unit: "days"; count: number };

export function autoClearRemainingDisplay(
  remainingMs: number,
): AutoClearRemainingDisplay {
  if (!Number.isFinite(remainingMs) || remainingMs < HOUR_MS) {
    return { unit: "soon" };
  }
  if (remainingMs < DAY_MS) {
    const hours = Math.round(remainingMs / HOUR_MS);
    if (hours >= 24) return { unit: "days", count: 1 };
    return { unit: "hours", count: Math.max(1, hours) };
  }
  return { unit: "days", count: Math.max(1, Math.round(remainingMs / DAY_MS)) };
}
