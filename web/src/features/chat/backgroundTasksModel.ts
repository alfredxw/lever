import type { BackgroundTask, Run } from "@/api/types.gen";

export function isActiveBackgroundTaskStatus(status: string): boolean {
  return status === "running" || status === "quiet";
}

export function getActiveBackgroundTasks(
  run?: Pick<Run, "status" | "backgroundTasks">,
): BackgroundTask[] {
  if (!run || run.status !== "running" || !run.backgroundTasks?.length) {
    return [];
  }
  return run.backgroundTasks.filter((task) =>
    isActiveBackgroundTaskStatus(task.status),
  );
}

export function isBackgroundWaitingRun(
  run?: Pick<Run, "status" | "backgroundTasks">,
): boolean {
  return getActiveBackgroundTasks(run).length > 0;
}

export function hasQuietBackgroundTask(
  tasks: readonly Pick<BackgroundTask, "status">[],
): boolean {
  return tasks.some((task) => task.status === "quiet");
}

export function earliestBackgroundStartMs(
  tasks: readonly Pick<BackgroundTask, "startedAt">[],
): number | null {
  let earliest: number | null = null;
  for (const task of tasks) {
    if (!task.startedAt) continue;
    const ms = Date.parse(task.startedAt);
    if (!Number.isFinite(ms)) continue;
    if (earliest === null || ms < earliest) {
      earliest = ms;
    }
  }
  return earliest;
}

export function formatBackgroundElapsed(
  startedAtMs: number | null,
  nowMs: number,
): string {
  if (startedAtMs === null) return "";
  const totalSec = Math.max(0, Math.floor((nowMs - startedAtMs) / 1000));
  const hours = Math.floor(totalSec / 3600);
  const mins = Math.floor((totalSec % 3600) / 60);
  const secs = totalSec % 60;
  if (hours > 0) {
    return `${hours}:${String(mins).padStart(2, "0")}:${String(secs).padStart(2, "0")}`;
  }
  return `${String(mins).padStart(2, "0")}:${String(secs).padStart(2, "0")}`;
}

export function quietDurationMinutes(
  silentSince: string | undefined,
  nowMs: number,
): number {
  if (!silentSince) return 5;
  const ms = Date.parse(silentSince);
  if (!Number.isFinite(ms)) return 5;
  return Math.max(1, Math.floor((nowMs - ms) / 60_000));
}
