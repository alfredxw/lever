import type { Item, Run } from "../../api/types.gen.ts";
import { isOptimisticRunId, optimisticRunId } from "../../api/sendCache.ts";

const STEER_TARGET_STATUSES = new Set([
  "starting",
  "running",
  "waiting_user",
]);

/**
 * Returns true when a queued run is already committed to steer into `activeRun`
 * and should render directly inside the active turn's conversation stream rather
 * than flashing inside the queued messages tray.
 */
export function isPendingSteerForActiveRun(
  run: Pick<Run, "status" | "steerRunId">,
  activeRun?: Pick<Run, "id" | "status">,
): boolean {
  if (run.status !== "queued") return false;
  if (!activeRun || !run.steerRunId || run.steerRunId !== activeRun.id) {
    return false;
  }
  return STEER_TARGET_STATUSES.has(activeRun.status);
}

function matchesOptimisticSteer(optimistic: Run, real: Run): boolean {
  if (!isOptimisticRunId(optimistic.id) || isOptimisticRunId(real.id)) {
    return false;
  }
  if (real.commandId) {
    if (
      optimistic.commandId === real.commandId ||
      optimistic.id === optimisticRunId(real.commandId)
    ) {
      return true;
    }
    if (optimistic.commandId) return false;
  }
  return (
    optimistic.sessionId === real.sessionId &&
    optimistic.steerRunId === real.steerRunId &&
    optimistic.input === real.input
  );
}

export function partitionSessionQueuedRuns(
  runs: readonly Run[] | undefined,
  sessionId: string | undefined,
  activeRun?: Pick<Run, "id" | "status">,
  excludeRunId?: string,
): { queuedRuns: Run[]; pendingSteerRuns: Run[] } {
  if (!runs?.length || !sessionId) {
    return { queuedRuns: [], pendingSteerRuns: [] };
  }
  const queuedRuns: Run[] = [];
  const rawSteers: Run[] = [];
  for (const run of runs) {
    if (run.sessionId !== sessionId || run.status !== "queued") continue;
    if (excludeRunId && run.id === excludeRunId) continue;
    if (isPendingSteerForActiveRun(run, activeRun)) {
      rawSteers.push(run);
    } else {
      queuedRuns.push(run);
    }
  }
  if (!rawSteers.length) {
    return { queuedRuns, pendingSteerRuns: [] };
  }
  const confirmed = rawSteers.filter((r) => !isOptimisticRunId(r.id));
  const pendingSteerRuns = rawSteers
    .filter(
      (candidate) =>
        !isOptimisticRunId(candidate.id) ||
        !confirmed.some((real) => matchesOptimisticSteer(candidate, real)),
    )
    .sort((a, b) => a.sequence - b.sequence);
  return { queuedRuns, pendingSteerRuns };
}

/**
 * Projects uncommitted pending steer runs onto their target active Run as inline
 * user items so they appear immediately in the conversation timeline and seamlessly
 * hand off to the canonical item once the provider calls NextSteer().
 */
export function withPendingSteers(
  run: Run,
  pendingSteers?: readonly Run[],
): Run {
  if (!pendingSteers?.length) return run;
  const existingUserIds = new Set<string>();
  const existingUserInputs = new Set<string>();
  for (const item of run.items) {
    if (item.kind !== "user") continue;
    existingUserIds.add(item.id);
    if (item.message?.input) existingUserInputs.add(item.message.input);
  }
  const extra: Item[] = [];
  const waitingForReady = Boolean(run.steerPending && !run.canSteer);
  for (const steer of pendingSteers) {
    if (steer.steerRunId !== run.id) continue;
    if (existingUserIds.has(steer.id)) continue;
    if (
      isOptimisticRunId(steer.id) &&
      steer.input &&
      existingUserInputs.has(steer.input)
    ) {
      continue;
    }
    extra.push({
      id: steer.id,
      kind: "user",
      title: "",
      status: waitingForReady ? "pending" : "running",
      text: steer.input,
      message: {
        id: steer.id,
        input: steer.input,
        attachments: steer.attachments,
        references: steer.references,
        quote: steer.quote,
        createdAt: steer.createdAt,
      },
    });
  }
  if (!extra.length) return run;
  return {
    ...run,
    items: [...run.items, ...extra],
  };
}

/**
 * Compact single-line/clamped summary preview for long queued messages while
 * collapsed. Preserves readable structure without stray raw newlines.
 */
export function queuedSummaryText(input: string): string {
  return input
    .replace(/\r\n?/g, "\n")
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean)
    .join(" ");
}

/**
 * Returns true when a queued message is multi-line or long enough to benefit
 * from default clamped preview with an explicit expand/collapse control.
 */
export function isLongQueuedMessage(input: string): boolean {
  const trimmed = input.trim();
  if (!trimmed) return false;
  return trimmed.includes("\n") || trimmed.length > 100;
}
