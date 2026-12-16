import type {
  Automation,
  AutomationRun,
  Issue,
  Request,
  TaskExecution,
  TaskQueueEntry,
} from "../../api/types.gen.ts";

export function notifyPolicyOf(
  plan: Pick<Automation, "notifyPolicy" | "quiet">,
): "always" | "actionable" | "silent" {
  if (
    plan.notifyPolicy === "always" ||
    plan.notifyPolicy === "actionable" ||
    plan.notifyPolicy === "silent"
  ) {
    return plan.notifyPolicy;
  }
  return plan.quiet ? "silent" : "always";
}

export function isSilentOutcome(run: AutomationRun, plan?: Automation) {
  if (run.status === "failed" || run.status === "waiting_user") return false;
  if (run.workItemIds?.length) return false;
  if (run.status === "skipped") return true;
  if (run.status !== "completed") return false;
  if (run.notificationState === "quiet") return true;
  if (run.notificationState === "active") return false;
  // Compatibility with hosts that do not project per-run state yet.
  return Boolean(plan && notifyPolicyOf(plan) === "silent");
}

export type AutomationTaskWorkflow = {
  taskId?: string;
  accepted?: boolean;
  closed?: boolean;
  queue?: TaskQueueEntry;
};

export function isAutomationRunDone(
  run: Pick<AutomationRun, "id" | "done" | "execution">,
  workflows?: ReadonlyMap<string, AutomationTaskWorkflow>,
) {
  return Boolean(
    run.done || run.execution?.done || workflows?.get(run.id)?.closed,
  );
}

export function isAutomationRunDismissible(
  run: Pick<AutomationRun, "id" | "status" | "done" | "execution">,
  workflows?: ReadonlyMap<string, AutomationTaskWorkflow>,
  effectiveStatus = run.status,
) {
  return effectiveStatus === "failed" && !isAutomationRunDone(run, workflows);
}

export function canReopenAutomationRun(
  run: Pick<AutomationRun, "id" | "status" | "done" | "execution">,
  workflows?: ReadonlyMap<string, AutomationTaskWorkflow>,
  effectiveStatus = run.status,
) {
  return (
    effectiveStatus === "failed" &&
    Boolean(run.done || run.execution?.done) &&
    !workflows?.get(run.id)?.closed
  );
}

export function runNeedsAttention(
  run: AutomationRun,
  requests: readonly Request[],
  workItemsById: ReadonlyMap<string, Pick<Issue, "id" | "done">>,
  workflows: ReadonlyMap<string, AutomationTaskWorkflow>,
  executions: ReadonlyMap<string, TaskExecution>,
) {
  if (run.status === "waiting_user") return true;
  if (
    run.execution?.runId &&
    requests.some((request) => request.runId === run.execution?.runId)
  )
    return true;
  if (run.status === "failed" && !isAutomationRunDone(run, workflows))
    return true;
  for (const id of run.workItemIds ?? []) {
    const item = workItemsById.get(id);
    if (!item || item.done) continue;
    const workflow = workflows.get(id);
    const execution = executions.get(id);
    if (
      !workflow?.accepted &&
      !workflow?.closed &&
      !workflow?.queue &&
      !execution
    )
      return true;
  }
  return false;
}
