import { useMemo } from "react";
import { useMutation, useQuery, type QueryClient } from "@tanstack/react-query";
import { clientApi } from "@/api/client";
import { useHost, useHostRegistry } from "@/api/hostContext";
import type {
  Issue,
  IssueBatchItemResult,
  IssueBatchResult,
  IssueBatchUpdate,
  IssueUpdate,
  TaskExecution,
  TaskQueueEntry,
} from "@/api/types.gen";
import { getActiveNoteClient } from "./noteAsset";
import type { TaskTarget } from "./useTaskDispatch";

export type TaskWorkflow = {
  taskId: string;
  accepted: boolean;
  closed: boolean;
  disposition?: "todo" | "deleted";
  snoozedUntil?: number;
  queue?: TaskQueueEntry;
};

export type TaskWorkflowAction =
  | "accept"
  | "unaccept"
  | "close"
  | "reopen"
  | "withdraw"
  | "todo"
  | "delete"
  | "snooze"
  | "unsnooze";

export type TaskWorkflowActionOptions = {
  queueId?: string;
  snoozedUntil?: number;
};

export type TaskWorkflowBatchResult = IssueBatchResult & {
  results: IssueBatchItemResult[];
};

export function issueToTaskWorkflow(issue: Issue): TaskWorkflow {
  return {
    taskId: issue.id,
    accepted: issue.status !== "triage",
    closed: Boolean(issue.archived),
    disposition: issue.returnedTodo ? "todo" : undefined,
    snoozedUntil: issue.snoozedUntil || undefined,
    queue: issue.queue,
  };
}

async function invalidateIssueWorkflowQueries(
  action: TaskWorkflowAction,
  id?: string,
  client: QueryClient = getActiveNoteClient(),
) {
  await Promise.all(
    [
      ["issues"],
      ...(id ? [["issues", id]] : []),
      ...(action === "todo" ||
      action === "delete" ||
      action === "close" ||
      action === "reopen"
        ? [["automation-runs"]]
        : []),
    ].map((queryKey) => client.invalidateQueries({ queryKey })),
  );
}

export async function changeTaskWorkflow(
  target: TaskTarget,
  action: TaskWorkflowAction,
  queueOrOptions?: string | TaskWorkflowActionOptions,
  client: QueryClient = getActiveNoteClient(),
) {
  const options: TaskWorkflowActionOptions =
    typeof queueOrOptions === "string"
      ? { queueId: queueOrOptions }
      : (queueOrOptions ?? {});
  if (action === "delete") {
    await clientApi(client, "/tasks/issues/" + target.id, undefined, "DELETE");
  } else {
    let patch: IssueUpdate;
    switch (action) {
      case "close":
        patch = { archived: true };
        break;
      case "reopen":
        patch = { archived: false };
        break;
      case "snooze":
        patch = { snoozedUntil: options.snoozedUntil ?? 0 };
        break;
      case "unsnooze":
        patch = { snoozedUntil: 0 };
        break;
      case "todo":
        patch = { action: "return_to_todo" };
        break;
      case "accept":
      case "unaccept":
      case "withdraw":
        patch = { action, queueId: options.queueId };
        break;
    }
    await clientApi<Issue>(client, "/tasks/issues/" + target.id, patch, "PATCH");
  }
  await invalidateIssueWorkflowQueries(action, target.id, client);
}

function mapBatchAction(action: TaskWorkflowAction): IssueBatchUpdate["action"] {
  switch (action) {
    case "close":
      return "archive";
    case "reopen":
      return "unarchive";
    case "todo":
      return "return_to_todo";
    default:
      return action;
  }
}

export async function batchChangeTaskWorkflow(
  targets: (TaskTarget & { queueId?: string })[],
  action: TaskWorkflowAction,
  options?: { snoozedUntil?: number },
  client: QueryClient = getActiveNoteClient(),
): Promise<TaskWorkflowBatchResult> {
  const raw = await clientApi<IssueBatchResult>(
    client,
    "/tasks/issues/batch",
    {
      ids: targets.map((target) => target.id),
      action: mapBatchAction(action),
      snoozedUntil: options?.snoozedUntil,
    } satisfies IssueBatchUpdate,
    "POST",
  );
  const result: TaskWorkflowBatchResult = {
    updated: raw.updated,
    skipped: raw.skipped,
    results: raw.results ?? [],
  };
  if (result.updated > 0) {
    await invalidateIssueWorkflowQueries(action, undefined, client);
  }
  return result;
}

export async function batchChangeTaskWorkflowMultiHost(
  targets: (TaskTarget & { queueId?: string })[],
  action: TaskWorkflowAction,
  resolveClient: (hostId?: string) => QueryClient,
  options?: { snoozedUntil?: number },
): Promise<TaskWorkflowBatchResult> {
  if (!targets.length) return { updated: 0, skipped: 0, results: [] };
  const byClient = new Map<QueryClient, (TaskTarget & { queueId?: string })[]>();
  for (const target of targets) {
    const client = resolveClient(target.hostId);
    const list = byClient.get(client);
    if (list) list.push(target);
    else byClient.set(client, [target]);
  }
  const partials = await Promise.all(
    [...byClient.entries()].map(([client, group]) =>
      batchChangeTaskWorkflow(group, action, options, client),
    ),
  );
  return {
    updated: partials.reduce((sum, item) => sum + item.updated, 0),
    skipped: partials.reduce((sum, item) => sum + item.skipped, 0),
    results: partials.flatMap((item) => item.results),
  };
}

export type TaskWorkflowMutationInput =
  | TaskWorkflowAction
  | {
      action: TaskWorkflowAction;
      snoozedUntil?: number;
      queueId?: string;
    };

export function useTaskWorkflowUpdate(
  target: TaskTarget | undefined,
  queueId?: string,
) {
  const host = useHost();
  const registry = useHostRegistry();
  return useMutation({
    mutationFn: (input: TaskWorkflowMutationInput) => {
      const targetHost =
        (target?.hostId && registry.getHost(target.hostId)) || host;
      if (typeof input === "string") {
        return changeTaskWorkflow(target!, input, { queueId }, targetHost.client);
      }
      return changeTaskWorkflow(
        target!,
        input.action,
        {
          queueId: input.queueId ?? queueId,
          snoozedUntil: input.snoozedUntil,
        },
        targetHost.client,
      );
    },
  });
}

export function useTaskActivity(visible: boolean) {
  const issuesQuery = useQuery({
    queryKey: ["issues"],
    queryFn: ({ client, signal }) =>
      clientApi<Issue[]>(client, "/tasks/issues", undefined, "GET", signal),
    enabled: visible,
    refetchOnWindowFocus: true,
  });
  const executions = useMemo(() => {
    const map = new Map<string, TaskExecution>();
    for (const issue of issuesQuery.data ?? []) {
      if (issue.execution) {
        map.set(issue.id, issue.execution);
      }
    }
    return map;
  }, [issuesQuery.data]);
  const workflows = useMemo(() => {
    const map = new Map<string, TaskWorkflow>();
    for (const issue of issuesQuery.data ?? []) {
      map.set(issue.id, issueToTaskWorkflow(issue));
    }
    return map;
  }, [issuesQuery.data]);
  return {
    runQuery: issuesQuery,
    workflowQuery: issuesQuery,
    executions,
    workflows,
  };
}
