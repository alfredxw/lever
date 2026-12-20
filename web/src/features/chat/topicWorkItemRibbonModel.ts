import type { Issue, Run } from "@/api/types.gen";

export type ActionableWorkRibbonStage = "plan_ready" | "review";

/**
 * Finds the work item explicitly executing in this session.
 * Never falls back to `issue.origin?.sessionId`, because a casual discussion topic
 * can spawn multiple work items that each run in their own dedicated execution topic.
 */
export function findBoundExecutionIssue(
  issues: readonly Issue[],
  sessionId: string,
  effectiveTaskId?: string,
): Issue | undefined {
  if (effectiveTaskId) {
    const byId = issues.find((item) => item.id === effectiveTaskId);
    if (byId) return byId;
  }
  if (!sessionId) return undefined;
  return issues.find((item) => item.execution?.sessionId === sessionId);
}

/**
 * Resolves whether a bound execution topic currently needs a top-level user decision.
 * Only `plan_ready` (read-only plan finished, ready to start execution) and `review`
 * (execution finished, ready to approve) warrant a top ribbon; passive stages such as
 * running, todo, done, or cancelled stay out of the way.
 */
export function resolveActionableWorkRibbonStage(
  issue: Pick<Issue, "done" | "status" | "boardStatus">,
  opts: {
    isRunning: boolean;
    latestRun?: Pick<Run, "status" | "disableWriteTools">;
  },
): ActionableWorkRibbonStage | null {
  if (opts.isRunning) return null;
  if (issue.done || issue.status === "done" || issue.status === "cancelled") {
    return null;
  }
  const isPlanRun = Boolean(opts.latestRun?.disableWriteTools);
  if (isPlanRun && opts.latestRun?.status === "completed") {
    return "plan_ready";
  }
  if (issue.boardStatus === "review") {
    return "review";
  }
  return null;
}
