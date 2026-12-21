import type { TopicLifecycleState } from "./topicListModel.ts";

export type DelegatedRowState =
  | "running"
  | "waiting"
  | "failed"
  | "unread"
  | "queued"
  | "paused"
  | "interrupted"
  | "cleared"
  | "done";

export type ClearableDelegatedTopic = {
  sessionId: string;
  unreadSequence: number;
  title: string;
};

export type DelegatedTopicMeta = {
  sessionId: string;
  title: string;
  lifecycle?: TopicLifecycleState;
  cleared?: boolean;
  canClear?: boolean;
  unreadSequence?: number;
  hasPendingRequest?: boolean;
};

export type DelegatedGroupSummaryItem = {
  status: string;
  hasPendingRequest?: boolean;
  meta?: DelegatedTopicMeta;
};

export type DelegatedGroupSummary = {
  total: number;
  running: number;
  waiting: number;
  failed: number;
  cleared: number;
  clearable: ClearableDelegatedTopic[];
};

const WORKING_STATUSES = new Set(["starting", "running", "cancelling"]);

export function isDelegatedWorkingStatus(status: string | undefined): boolean {
  return Boolean(status && WORKING_STATUSES.has(status));
}

export function classifyDelegatedRowState({
  status,
  lifecycle,
  hasPendingRequest = false,
  unread = false,
  cleared = false,
}: {
  status?: string;
  lifecycle?: TopicLifecycleState;
  hasPendingRequest?: boolean;
  unread?: boolean;
  cleared?: boolean;
}): DelegatedRowState {
  if (cleared || lifecycle === "cleared") return "cleared";
  if (
    hasPendingRequest ||
    lifecycle === "waiting_user" ||
    status === "waiting_user"
  ) {
    return "waiting";
  }
  if (lifecycle === "running" || isDelegatedWorkingStatus(status)) {
    return "running";
  }
  if (lifecycle === "failed" || status === "failed") return "failed";
  if (lifecycle === "queued" || status === "queued") return "queued";
  if (lifecycle === "paused" || status === "paused") return "paused";
  if (lifecycle === "interrupted" || status === "interrupted") {
    return "interrupted";
  }
  if (unread || lifecycle === "unread") return "unread";
  return "done";
}

export function summarizeDelegatedGroup(
  items: readonly DelegatedGroupSummaryItem[],
): DelegatedGroupSummary {
  let running = 0;
  let waiting = 0;
  let failed = 0;
  let cleared = 0;
  const clearable: ClearableDelegatedTopic[] = [];

  for (const item of items) {
    const meta = item.meta;
    const rowState = classifyDelegatedRowState({
      status: item.status,
      lifecycle: meta?.lifecycle,
      hasPendingRequest: item.hasPendingRequest || meta?.hasPendingRequest,
      cleared: meta?.cleared,
    });
    if (rowState === "running") running += 1;
    else if (rowState === "waiting") waiting += 1;
    else if (rowState === "failed") failed += 1;
    else if (rowState === "cleared") cleared += 1;

    if (meta?.canClear && !meta.cleared && meta.sessionId) {
      clearable.push({
        sessionId: meta.sessionId,
        unreadSequence: meta.unreadSequence ?? 0,
        title: meta.title,
      });
    }
  }

  return {
    total: items.length,
    running,
    waiting,
    failed,
    cleared,
    clearable,
  };
}

export function filterVisibleDelegatedItems<T extends { cleared?: boolean }>(
  items: readonly T[],
  hideCleared: boolean,
): T[] {
  if (!hideCleared || items.length <= 1) return [...items];
  return items.filter((item) => !item.cleared);
}
