import type { TaskStatus } from "./noteDocumentCore";

export type SnoozePresetId =
  | "1h"
  | "3h"
  | "tomorrow"
  | "3days"
  | "nextMonday";

export const snoozePresetOrder: readonly SnoozePresetId[] = [
  "1h",
  "3h",
  "tomorrow",
  "3days",
  "nextMonday",
] as const;

export function isTaskSnoozed(
  task: { status: TaskStatus; snoozedUntil?: number },
  nowMs: number,
): boolean {
  return (
    !!task.snoozedUntil &&
    task.snoozedUntil > nowMs &&
    task.status !== "done" &&
    task.status !== "cancelled" &&
    task.status !== "closed"
  );
}

export function isTaskSnoozeEnded(
  task: { status: TaskStatus; snoozedUntil?: number },
  nowMs: number,
): boolean {
  return (
    !!task.snoozedUntil &&
    task.snoozedUntil <= nowMs &&
    task.status !== "done" &&
    task.status !== "cancelled" &&
    task.status !== "closed"
  );
}

export function canSnoozeTask(task: { status: TaskStatus }): boolean {
  return (
    task.status !== "done" &&
    task.status !== "cancelled" &&
    task.status !== "closed"
  );
}

/**
 * Computes a local wall-clock timestamp (Unix ms) for quick snooze presets.
 * Multi-day presets wake at 09:00 local time so deferred work surfaces at the
 * start of the workday rather than late at night.
 */
export function computeSnoozePresetUntil(
  preset: SnoozePresetId,
  nowMs: number,
): number {
  const now = new Date(nowMs);
  switch (preset) {
    case "1h":
      return nowMs + 60 * 60 * 1000;
    case "3h":
      return nowMs + 3 * 60 * 60 * 1000;
    case "tomorrow": {
      const target = new Date(
        now.getFullYear(),
        now.getMonth(),
        now.getDate() + 1,
        9,
        0,
        0,
        0,
      );
      return target.getTime();
    }
    case "3days": {
      const target = new Date(
        now.getFullYear(),
        now.getMonth(),
        now.getDate() + 3,
        9,
        0,
        0,
        0,
      );
      return target.getTime();
    }
    case "nextMonday": {
      const day = now.getDay(); // 0 = Sun, 1 = Mon, ...
      const daysUntilMonday = day === 0 ? 1 : 8 - day;
      const target = new Date(
        now.getFullYear(),
        now.getMonth(),
        now.getDate() + daysUntilMonday,
        9,
        0,
        0,
        0,
      );
      return target.getTime();
    }
  }
}

export function formatSnoozeUntilLabel(
  snoozedUntil: number,
  nowMs: number,
  labels: { today: string; tomorrow: string },
  locale: string,
): string {
  const target = new Date(snoozedUntil);
  const now = new Date(nowMs);
  const startOfToday = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate(),
  ).getTime();
  const startOfTarget = new Date(
    target.getFullYear(),
    target.getMonth(),
    target.getDate(),
  ).getTime();
  const dayDiff = Math.round((startOfTarget - startOfToday) / 86_400_000);
  const timeText = new Intl.DateTimeFormat(locale, {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  }).format(target);
  if (dayDiff === 0) return `${labels.today} ${timeText}`;
  if (dayDiff === 1) return `${labels.tomorrow} ${timeText}`;
  const dateText = new Intl.DateTimeFormat(locale, {
    month: "short",
    day: "numeric",
    ...(target.getFullYear() !== now.getFullYear() ? { year: "numeric" } : {}),
  }).format(target);
  return `${dateText} ${timeText}`;
}

export function computeRangeSelection(
  orderedIds: readonly string[],
  current: ReadonlySet<string>,
  anchorId: string | undefined,
  targetId: string,
  checked: boolean,
): Set<string> {
  const visible = new Set(orderedIds);
  const next = new Set([...current].filter((id) => visible.has(id)));
  const start = anchorId ? orderedIds.indexOf(anchorId) : -1;
  const end = orderedIds.indexOf(targetId);
  if (start >= 0 && end >= 0) {
    const [from, to] = start <= end ? [start, end] : [end, start];
    for (let i = from; i <= to; i++) {
      if (checked) next.add(orderedIds[i]);
      else next.delete(orderedIds[i]);
    }
    return next;
  }
  if (checked) next.add(targetId);
  else next.delete(targetId);
  return next;
}

export function isHiddenFromDefaultBoard(
  task: { status: TaskStatus; snoozedUntil?: number },
  options: {
    statusFilter?: readonly string[];
    consumingOnly?: boolean;
    hasSearch?: boolean;
    hasPendingRequest?: boolean;
    nowMs: number;
  },
): boolean {
  if (task.status === "closed" && !options.statusFilter?.includes("closed")) {
    return true;
  }
  if (
    task.status === "cancelled" &&
    !options.statusFilter?.includes("cancelled")
  ) {
    return true;
  }
  if (
    task.status === "unconfirmed" &&
    !options.statusFilter?.includes("unconfirmed")
  ) {
    return true;
  }
  if (
    !options.consumingOnly &&
    !options.hasSearch &&
    !options.hasPendingRequest &&
    task.status !== "running" &&
    isTaskSnoozed(task, options.nowMs)
  ) {
    return true;
  }
  return false;
}

export type TriageInboxReason =
  | "request"
  | "attention"
  | "deadline"
  | "snoozed"
  | "review"
  | "unconfirmed";

export function resolveInboxReason(
  task: {
    status: TaskStatus;
    snoozedUntil?: number;
    execution?: { runId?: string };
    queue?: { error?: string };
    deadline?: { attentionActive?: boolean };
  },
  requestRunIds: ReadonlySet<string>,
  nowMs: number,
): TriageInboxReason | undefined {
  if (
    task.status === "closed" ||
    task.status === "cancelled" ||
    task.status === "done"
  )
    return undefined;
  if (task.execution?.runId && requestRunIds.has(task.execution.runId)) {
    return "request";
  }
  if (isTaskSnoozed(task, nowMs)) return undefined;
  if (task.status === "attention" || !!task.queue?.error) return "attention";
  if (task.deadline?.attentionActive) return "deadline";
  if (isTaskSnoozeEnded(task, nowMs)) return "snoozed";
  if (task.status === "review") return "review";
  if (task.status === "unconfirmed") return "unconfirmed";
  return undefined;
}
