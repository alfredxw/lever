import type { Run, ScriptNotification } from "../../api/types.gen.ts";

export type LiveTurnPhase =
  | "ready"
  | "executing"
  | "executing_followup"
  | "followup_completed"
  | "followup_failed";

export interface LiveTurnTool {
  id: string;
  title: string;
  status: string;
}

export interface LiveTurnContext {
  phase: LiveTurnPhase;
  targetRun?: Run;
  baseRun?: Run;
  latestReply?: string;
  notifications: ScriptNotification[];
  taskPrompt?: string;
  followUpCount: number;
  recentTools: LiveTurnTool[];
  error?: string;
  activityAt?: string;
  isolatedEarlierCycles: boolean;
}

const ACTIVE_RUN_STATUSES = new Set([
  "queued",
  "starting",
  "running",
  "waiting_user",
  "cancelling",
]);

const IGNORED_RUN_STATUSES = new Set(["steering", "steered", "cancelled"]);

export function isLiveRunActive(status?: string): boolean {
  return Boolean(status && ACTIVE_RUN_STATUSES.has(status));
}

function runTimeMs(run: Run): number {
  const raw = run.finishedAt || run.startedAt || run.createdAt;
  if (!raw) return 0;
  const parsed = Date.parse(raw);
  return Number.isFinite(parsed) ? parsed : 0;
}

function compareRunsAscending(a: Run, b: Run): number {
  const aSeq = a.sequence > 0 ? a.sequence : Number.MAX_SAFE_INTEGER;
  const bSeq = b.sequence > 0 ? b.sequence : Number.MAX_SAFE_INTEGER;
  if (aSeq !== bSeq) return aSeq - bSeq;
  const timeDiff = runTimeMs(a) - runTimeMs(b);
  if (timeDiff !== 0) return timeDiff;
  return a.id.localeCompare(b.id);
}

/**
 * Extracts lossless Markdown from a Run's items:
 * - Preserves all trailing text blocks after the last tool step.
 * - If substantial text (e.g. analysis/draft) appeared before a final tool step
 *   (like `lever run notify`) and only a short closing line followed, joins all
 *   text blocks so drafts and context are never dropped.
 * - Falls back to pre-tool text when a run paused/failed before emitting a
 *   trailing answer.
 */
export function extractRunMarkdown(run: Run | undefined): string | undefined {
  if (!run?.items?.length) return undefined;

  const nonEmptyTexts: Array<{ idx: number; text: string }> = [];
  let lastToolIdx = -1;
  for (let i = 0; i < run.items.length; i++) {
    const it = run.items[i];
    if (it.kind === "tool") {
      lastToolIdx = i;
    } else if (it.kind === "text") {
      const trimmed = it.text?.trim();
      if (trimmed) {
        nonEmptyTexts.push({ idx: i, text: trimmed });
      }
    }
  }

  if (!nonEmptyTexts.length) return undefined;
  if (lastToolIdx < 0) {
    return nonEmptyTexts.map((entry) => entry.text).join("\n\n");
  }

  const earlier = nonEmptyTexts.filter((entry) => entry.idx < lastToolIdx);
  const trailing = nonEmptyTexts.filter((entry) => entry.idx > lastToolIdx);

  if (!trailing.length) {
    return earlier.map((entry) => entry.text).join("\n\n");
  }
  if (!earlier.length) {
    return trailing.map((entry) => entry.text).join("\n\n");
  }

  const trailingJoined = trailing.map((entry) => entry.text).join("\n\n");
  const earlierJoined = earlier.map((entry) => entry.text).join("\n\n");

  // Preserve substantial earlier content (e.g., investigation + draft written
  // before calling `lever run notify`) whenever the trailing text is brief.
  const earlierSubstantial =
    earlierJoined.length >= 160 || earlierJoined.includes("\n");
  if (earlierSubstantial && trailingJoined.length < 180) {
    return nonEmptyTexts.map((entry) => entry.text).join("\n\n");
  }

  return trailingJoined;
}

function extractRecentTools(run: Run | undefined): LiveTurnTool[] {
  if (!run?.items?.length) return [];
  return run.items
    .filter((it) => it.kind === "tool" && (it.title?.trim() || it.toolAction))
    .slice(-4)
    .map((it) => ({
      id: it.id,
      title: it.title?.trim() || it.toolAction || "tool",
      status: it.status || "completed",
    }));
}

/**
 * Projects a session's runs (which `/sessions/:id/runs` returns in DESC order)
 * merged with live streaming runs from `overview.runs` into a single,
 * cycle-isolated, chronologically accurate live turn view for Pending cards.
 */
export function extractLiveTurnContext(params: {
  sessionRuns?: readonly Run[];
  liveOverviewRuns?: readonly Run[];
  sessionId?: string;
  baseRunId?: string;
  preferredRunId?: string;
  nextFireSequence?: number;
}): LiveTurnContext {
  const {
    sessionRuns,
    liveOverviewRuns,
    sessionId,
    baseRunId,
    preferredRunId,
    nextFireSequence,
  } = params;

  const byId = new Map<string, Run>();
  for (const run of sessionRuns ?? []) {
    if (!run || run.superseded) continue;
    byId.set(run.id, run);
  }
  for (const live of liveOverviewRuns ?? []) {
    if (!live || live.superseded) continue;
    if (sessionId && live.sessionId !== sessionId) continue;
    const existing = byId.get(live.id);
    if (
      !existing ||
      isLiveRunActive(live.status) ||
      (live.items?.length ?? 0) >= (existing.items?.length ?? 0)
    ) {
      byId.set(live.id, live);
    }
  }

  const allNonSuperseded = [...byId.values()].filter(
    (run) =>
      !IGNORED_RUN_STATUSES.has(run.status) ||
      (baseRunId !== undefined && run.id === baseRunId),
  );
  if (!allNonSuperseded.length) {
    return {
      phase: "ready",
      notifications: [],
      followUpCount: 0,
      recentTools: [],
      isolatedEarlierCycles: false,
    };
  }

  const ordered = allNonSuperseded.sort(compareRunsAscending);

  const baseRun = baseRunId
    ? ordered.find((run) => run.id === baseRunId)
    : undefined;
  const hasNextBoundary = Boolean(nextFireSequence && nextFireSequence > 0);

  let windowRuns: Run[];
  let isolatedEarlierCycles = false;
  if (baseRun && baseRun.sequence > 0) {
    windowRuns = ordered.filter(
      (run) =>
        run.sequence === 0 ||
        (run.sequence >= baseRun.sequence &&
          (!hasNextBoundary || run.sequence < nextFireSequence!)),
    );
    isolatedEarlierCycles = ordered.some(
      (run) => run.sequence > 0 && run.sequence < baseRun.sequence,
    );
  } else if (hasNextBoundary) {
    windowRuns = ordered.filter(
      (run) => run.sequence === 0 || run.sequence < nextFireSequence!,
    );
  } else {
    windowRuns = ordered;
  }

  if (!windowRuns.length) {
    windowRuns = ordered;
  }

  let targetRun: Run | undefined;
  let phase: LiveTurnPhase = "ready";
  let followUpCount = 0;

  if (baseRun) {
    const followUps = windowRuns.filter(
      (run) =>
        run.id !== baseRun.id &&
        !run.automationId &&
        (run.sequence === 0 ||
          baseRun.sequence === 0 ||
          run.sequence > baseRun.sequence),
    );
    followUpCount = followUps.length;
    if (followUps.length > 0) {
      targetRun = followUps[followUps.length - 1];
      if (isLiveRunActive(targetRun.status)) {
        phase = "executing_followup";
      } else if (
        targetRun.status === "failed" ||
        targetRun.status === "unknown"
      ) {
        phase = "followup_failed";
      } else {
        phase = "followup_completed";
      }
    } else {
      targetRun =
        (preferredRunId
          ? windowRuns.find((run) => run.id === preferredRunId)
          : undefined) ?? baseRun;
      phase = isLiveRunActive(targetRun.status) ? "executing" : "ready";
    }
  } else {
    targetRun =
      (preferredRunId
        ? windowRuns.find((run) => run.id === preferredRunId)
        : undefined) ?? windowRuns[windowRuns.length - 1];

    if (
      baseRunId &&
      targetRun &&
      targetRun.id !== baseRunId &&
      !targetRun.automationId
    ) {
      followUpCount = 1;
      if (isLiveRunActive(targetRun.status)) {
        phase = "executing_followup";
      } else if (
        targetRun.status === "failed" ||
        targetRun.status === "unknown"
      ) {
        phase = "followup_failed";
      } else {
        phase = "followup_completed";
      }
    } else if (targetRun && isLiveRunActive(targetRun.status)) {
      phase = "executing";
    }
  }

  const latestReply = extractRunMarkdown(targetRun);
  // Receipts remain visible in chat history, not among pending choices.
  const notifications = targetRun?.notifications?.filter((n) => !n.acted) ?? [];

  let taskPrompt = targetRun?.input?.trim() || "";
  if (!taskPrompt && !baseRun) {
    for (let i = windowRuns.length - 1; i >= 0; i--) {
      if (windowRuns[i].input?.trim()) {
        taskPrompt = windowRuns[i].input.trim();
        break;
      }
    }
  }

  const recentTools = extractRecentTools(targetRun);
  const activityAt =
    targetRun?.finishedAt || targetRun?.startedAt || targetRun?.createdAt;
  const error = targetRun?.error?.trim() || undefined;

  return {
    phase,
    targetRun,
    baseRun,
    latestReply,
    notifications,
    taskPrompt: taskPrompt || undefined,
    followUpCount,
    recentTools,
    error,
    activityAt,
    isolatedEarlierCycles,
  };
}
