import { useMemo } from "react";
import { useQuery, type QueryClient } from "@tanstack/react-query";
import { Transform } from "@tiptap/pm/transform";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { active, clientApi } from "@/api/client";
import type { HostId } from "@/api/hostContext";
import type {
  Agent,
  Issue,
  IssueCreate,
  IssueUpdate,
  Plugin,
  Request,
  TaskExecution,
  TaskNote,
  TaskNoteSummary,
  TaskQueueEntry,
  TaskRecord,
  WorkItemPriority,
} from "@/api/types.gen";
import { getActiveNoteClient } from "./noteAsset";
import { taskNoteQuery } from "./noteQueries";
import {
  taskBlocks,
  taskStatus,
  type TaskStatus,
} from "./taskDocument";
import type { TaskDispatchTarget, TaskTarget } from "./useTaskDispatch";
import {
  changeTaskNoteDocument,
  noteDraftDocument,
  saveTaskNote,
  TaskNoteConflict,
  taskNoteSnapshot,
  useTaskDrafts,
} from "./useTaskNote";
import {
  defaultReminderSettings,
  issueLocalDeadline,
  resolveTaskDeadline,
  useTaskReminderSettings,
  type EffectiveTaskDeadline,
} from "./taskDeadlines";
import {
  issueToTaskWorkflow,
  type TaskWorkflow,
} from "./taskWorkflow";
import {
  isTaskSnoozed,
  resolveInboxReason,
  type TriageInboxReason,
} from "./taskTriageLogic";

export type BoardTask = TaskDispatchTarget & {
  hostId?: HostId;
  hostName?: string;
  issue?: Issue;
  status: TaskStatus;
  snoozedUntil?: number;
  noteTitle?: string;
  agent?: Agent;
  execution?: TaskExecution;
  queue?: TaskQueueEntry;
  project: string;
  source: string;
  sourceName?: string;
  pluginId?: string;
  contributionId?: string;
  externalUrl?: string;
  localNote?: string;
  kind?: string;
  remote?: string;
  reference?: string;
  priority?: WorkItemPriority | "";
  createdByAgentId?: string;
  body?: string;
  summary?: string;
  meta?: string[];
  updatedAt?: string;
  deadline?: EffectiveTaskDeadline;
};

export const columnsByStatus = [
  "todo",
  "queued",
  "running",
  "review",
  "done",
] as const;

export function taskColumn(status: TaskStatus) {
  if (status === "unconfirmed") return "todo";
  if (status === "attention") return "running";
  return status;
}

export function needsAttention(task: BoardTask) {
  return task.status === "attention" || !!task.queue?.error;
}

export function hasUnfinishedTaskRun(execution?: TaskExecution) {
  return (
    !!execution &&
    (active(execution.status) ||
      execution.status === "paused" ||
      execution.status === "queued")
  );
}

export function canHandOffTask(
  task: Pick<BoardTask, "record" | "status" | "execution">,
) {
  return (
    task.record !== "automation" &&
    (task.status === "todo" || task.status === "unconfirmed") &&
    !hasUnfinishedTaskRun(task.execution)
  );
}

export function isActiveConsumption(task: BoardTask) {
  return (
    task.status === "running" ||
    task.status === "attention" ||
    task.status === "queued"
  );
}

export function pendingRequestRunIds(requests: Request[]) {
  const ids = new Set<string>();
  for (const request of requests) {
    if (request.status === "pending" && request.runId) ids.add(request.runId);
  }
  return ids;
}

export type InboxReason = TriageInboxReason;

export function taskInboxReason(
  task: BoardTask,
  requestRunIds: ReadonlySet<string>,
  nowMs = Date.now(),
): InboxReason | undefined {
  return resolveInboxReason(task, requestRunIds, nowMs);
}

const inboxRank: Record<InboxReason, number> = {
  request: 0,
  attention: 1,
  deadline: 2,
  snoozed: 3,
  review: 4,
  unconfirmed: 5,
};

const priorityOrder: Record<string, number> = {
  urgent: 0,
  high: 1,
  medium: 2,
  low: 3,
};

export function priorityRank(priority?: string) {
  return priority && priority in priorityOrder ? priorityOrder[priority] : 4;
}

export function compareTasksByDeadline(a: BoardTask, b: BoardTask) {
  const dueA = a.deadline?.dueAt ?? 0;
  const dueB = b.deadline?.dueAt ?? 0;
  if (dueA > 0 && dueB > 0) {
    if (dueA !== dueB) return dueA - dueB;
  } else if (dueA > 0) {
    return -1;
  } else if (dueB > 0) {
    return 1;
  }
  const unconfirmedDiff =
    Number(b.status === "unconfirmed") - Number(a.status === "unconfirmed");
  if (unconfirmedDiff !== 0) return unconfirmedDiff;
  const prioDiff = priorityRank(a.priority) - priorityRank(b.priority);
  if (prioDiff !== 0) return prioDiff;
  const timeA = a.updatedAt ?? "";
  const timeB = b.updatedAt ?? "";
  return timeB.localeCompare(timeA);
}

export function compareTasksByPriority(a: BoardTask, b: BoardTask) {
  const unconfirmedDiff =
    Number(b.status === "unconfirmed") - Number(a.status === "unconfirmed");
  if (unconfirmedDiff !== 0) return unconfirmedDiff;
  const prioDiff = priorityRank(a.priority) - priorityRank(b.priority);
  if (prioDiff !== 0) return prioDiff;
  const dueA = a.deadline?.dueAt ?? 0;
  const dueB = b.deadline?.dueAt ?? 0;
  if (dueA > 0 && dueB > 0 && dueA !== dueB) return dueA - dueB;
  if (dueA > 0) return -1;
  if (dueB > 0) return 1;
  return 0;
}

export function sortInboxTasks(
  tasks: BoardTask[],
  requestRunIds: ReadonlySet<string>,
  nowMs = Date.now(),
) {
  return tasks
    .filter((task) => taskInboxReason(task, requestRunIds, nowMs) !== undefined)
    .sort((a, b) => {
      const rankDiff =
        inboxRank[taskInboxReason(a, requestRunIds, nowMs)!] -
        inboxRank[taskInboxReason(b, requestRunIds, nowMs)!];
      if (rankDiff !== 0) return rankDiff;
      const dueA = a.deadline?.dueAt ?? 0;
      const dueB = b.deadline?.dueAt ?? 0;
      if (dueA > 0 && dueB > 0 && dueA !== dueB) return dueA - dueB;
      if (dueA > 0 && dueB === 0) return -1;
      if (dueB > 0 && dueA === 0) return 1;
      const prioDiff = priorityRank(a.priority) - priorityRank(b.priority);
      if (prioDiff !== 0) return prioDiff;
      const timeA = a.execution?.activityAt ?? a.updatedAt ?? "";
      const timeB = b.execution?.activityAt ?? b.updatedAt ?? "";
      return timeB.localeCompare(timeA);
    });
}

export function sortSnoozedTasks(tasks: BoardTask[], nowMs = Date.now()) {
  return tasks
    .filter((task) => isTaskSnoozed(task, nowMs))
    .sort((a, b) => (a.snoozedUntil ?? 0) - (b.snoozedUntil ?? 0));
}

export type AgentQueueMetrics = {
  hostId?: HostId;
  hostName?: string;
  agent: Agent;
  running: number;
  concurrency: number;
  queued: number;
  queueErrors: number;
  attention: number;
  paused: boolean;
  intervalMinutes: number;
  nextStartAt: number;
};

export function buildAgentQueueMetrics(
  agents: Agent[],
  tasks: BoardTask[],
  requestRunIds: ReadonlySet<string>,
  hostMeta?: { hostId: HostId; hostName?: string },
): AgentQueueMetrics[] {
  const byAgent = new Map<string, AgentQueueMetrics>();
  for (const agent of agents) {
    if (agent.archived) continue;
    byAgent.set(agent.id, {
      hostId: hostMeta?.hostId,
      hostName: hostMeta?.hostName,
      agent,
      running: 0,
      concurrency: Math.max(1, agent.profile.taskConcurrency ?? 1),
      queued: 0,
      queueErrors: 0,
      attention: 0,
      paused: !!agent.profile.taskQueuePaused,
      intervalMinutes: agent.profile.taskStartIntervalMinutes ?? 0,
      nextStartAt: 0,
    });
  }
  for (const task of tasks) {
    const id = task.agentId;
    if (id) {
      const metrics = byAgent.get(id);
      if (metrics) {
        if (
          task.execution &&
          (active(task.execution.status) || task.execution.status === "queued")
        ) {
          metrics.running += 1;
        }
        if (
          needsAttention(task) ||
          (task.execution?.runId && requestRunIds.has(task.execution.runId))
        ) {
          metrics.attention += 1;
        }
      }
    }
    const queue = task.queue;
    if (queue) {
      const metrics = byAgent.get(queue.agentId);
      if (metrics) {
        if (queue.error) {
          metrics.queueErrors += 1;
        } else {
          metrics.queued += 1;
          if (queue.nextStartAt && queue.nextStartAt > metrics.nextStartAt) {
            metrics.nextStartAt = queue.nextStartAt;
          }
        }
      }
    }
  }
  return [...byAgent.values()];
}

export type QueueWaitState =
  | { kind: "error"; message: string }
  | { kind: "paused" }
  | { kind: "cooldown"; remainingMs: number }
  | { kind: "slots" }
  | { kind: "ready" };

export function queueWaitState(
  queue: TaskQueueEntry | undefined,
  metrics: AgentQueueMetrics | undefined,
  nowMs: number,
): QueueWaitState | undefined {
  if (!queue) return undefined;
  if (queue.error) return { kind: "error", message: queue.error };
  if (metrics?.paused) return { kind: "paused" };
  if (metrics && metrics.running >= metrics.concurrency)
    return { kind: "slots" };
  if (queue.nextStartAt && queue.nextStartAt > nowMs) {
    return { kind: "cooldown", remainingMs: queue.nextStartAt - nowMs };
  }
  return { kind: "ready" };
}

export function formatWaitDuration(ms: number, t?: TFunction) {
  const seconds = Math.max(1, Math.ceil(ms / 1000));
  if (seconds < 60)
    return t ? t("chat.durationSeconds", { count: seconds }) : `${seconds}s`;
  const minutes = Math.ceil(seconds / 60);
  return t ? t("chat.durationMinutes", { count: minutes }) : `${minutes}m`;
}

export async function patchIssue(
  id: string,
  patch: IssueUpdate,
  client: QueryClient = getActiveNoteClient(),
) {
  const updated = await clientApi<Issue>(
    client,
    `/tasks/issues/${id}`,
    patch,
    "PATCH",
  );
  void Promise.all([
    client.invalidateQueries({ queryKey: ["issues"] }),
    client.invalidateQueries({ queryKey: ["issues", id] }),
    ...(updated.noteId
      ? [client.invalidateQueries({ queryKey: ["task-note", updated.noteId] })]
      : []),
  ]);
  return updated;
}

export async function promoteNoteTaskToIssue(
  input: {
    noteId: string;
    noteTaskId: string;
    assigneeAgentId?: string;
  },
  client: QueryClient = getActiveNoteClient(),
) {
  await saveTaskNote(input.noteId, client);
  const created = await clientApi<Issue>(
    client,
    "/tasks/issues",
    {
      sourceKind: "note",
      noteId: input.noteId,
      noteTaskId: input.noteTaskId,
      title: "",
      assigneeAgentId: input.assigneeAgentId,
    } satisfies IssueCreate,
    "POST",
  );
  await client.invalidateQueries({ queryKey: ["issues"] });
  return created;
}

export async function setTaskDoneState(
  target: TaskTarget,
  done: boolean,
  sourceRemovedMessage: string,
  client: QueryClient = getActiveNoteClient(),
) {
  const { id, record, noteId } = target;
  const cachedIssues = client.getQueryData<Issue[]>(["issues"]);
  const hasPromotedIssue =
    record !== "note" || cachedIssues?.some((item) => item.id === id);

  if (hasPromotedIssue) {
    await patchIssue(id, { done }, client);
    return;
  }

  if (!noteId) throw new Error(sourceRemovedMessage);
  const note =
    client.getQueryData<TaskNote>(["task-note", noteId]) ??
    (await client.fetchQuery(taskNoteQuery(noteId)));
  if (!note) throw new Error(sourceRemovedMessage);
  const snapshot = taskNoteSnapshot(note, client);
  if (snapshot.error instanceof TaskNoteConflict) throw snapshot.error;
  const before = noteDraftDocument(snapshot);
  const block = taskBlocks(before).find((item) => item.id === id);
  if (!block?.title) throw new Error(sourceRemovedMessage);
  const after = new Transform(before).setNodeAttribute(
    block.pos,
    "done",
    done,
  ).doc;
  changeTaskNoteDocument(snapshot.note, before, after, client);
  await saveTaskNote(note.id, client);
}

function issueRecord(issue: Issue): TaskRecord {
  switch (issue.sourceKind) {
    case "external":
      return "external";
    case "note":
      return "note";
    case "automation":
      return "automation";
    default:
      return "workItem";
  }
}

export function issueToTaskStatus(issue: Issue): TaskStatus {
  switch (issue.boardStatus) {
    case "triage":
      return "unconfirmed";
    case "archived":
      return "closed";
    case "todo":
    case "queued":
    case "running":
    case "attention":
    case "review":
    case "done":
      return issue.boardStatus;
    default:
      return taskStatus(
        { done: issue.done },
        issue.execution,
        issueToTaskWorkflow(issue),
        issue.status === "triage",
      );
  }
}

export function useBoardTasks({
  visible,
  notes,
  noteList,
  agents,
  nowMs = Date.now(),
}: {
  visible: boolean;
  notes: TaskNoteSummary[];
  noteList?: { isPending: boolean; error: Error | null; refetch: () => void };
  agents: Agent[];
  executions?: Map<string, TaskExecution>;
  workflows?: Map<string, TaskWorkflow>;
  nowMs?: number;
}) {
  const { t } = useTranslation();
  const drafts = useTaskDrafts();
  // Unified Issues query — backend projects boardStatus, execution, and queue.
  const issuesQuery = useQuery({
    queryKey: ["issues"],
    queryFn: ({ client, signal }) =>
      clientApi<Issue[]>(client, "/tasks/issues", undefined, "GET", signal),
    enabled: visible,
    refetchOnWindowFocus: true,
  });
  const reminderSettingsQuery = useTaskReminderSettings(visible);
  const reminderSettings =
    reminderSettingsQuery.data ?? defaultReminderSettings;
  const plugins = useQuery({
    queryKey: ["plugins"],
    queryFn: ({ client, signal }) =>
      clientApi<Plugin[]>(client, "/plugins", undefined, "GET", signal),
    enabled: visible,
  });

  const sourceLabels = useMemo(
    () =>
      new Map([
        ["written", t("tasks.source.written")],
        ["workItem", t("tasks.source.workItem")],
        ["agent", t("tasks.source.agent")],
        ["github", t("tasks.source.github")],
        ["automation", t("automations.title")],
        ...(plugins.data?.flatMap((plugin) =>
          (plugin.manifest.contributes.taskSources ?? []).map(
            ({ id, name }) => [id, name] as const,
          ),
        ) ?? []),
      ]),
    [plugins.data, t],
  );

  const noteTitlesById = useMemo(
    () =>
      new Map(
        notes.map((n) => [n.id, n.title.trim() || t("tasks.note")] as const),
      ),
    [notes, t],
  );

  const tasks = useMemo(() => {
    const agentsById = new Map(agents.map((agent) => [agent.id, agent]));
    const mapped: BoardTask[] = [];
    const notesReady = !!noteList && !noteList.isPending && !noteList.error;

    for (const issue of issuesQuery.data ?? []) {
      if (
        notesReady &&
        issue.sourceKind === "note" &&
        issue.noteId &&
        !noteTitlesById.has(issue.noteId)
      ) {
        continue;
      }

      const execution = issue.execution;
      const queue = !execution ? issue.queue : undefined;
      const agentId =
        execution?.agentId ??
        queue?.agentId ??
        (issue.assigneeAgentId || undefined);
      const status = issueToTaskStatus(issue);
      const deadline = resolveTaskDeadline({
        local: issueLocalDeadline(issue),
        externalDueAt:
          issue.sourceKind === "external" ? issue.dueAt : undefined,
        externalDueDate:
          issue.sourceKind === "external" ? issue.dueDate : undefined,
        done: status === "done",
        closed: status === "closed",
        settings: reminderSettings,
        nowMs,
      });
      const record = issueRecord(issue);
      mapped.push({
        id: issue.id,
        issue,
        record,
        title: issue.title,
        status,
        snoozedUntil: issue.snoozedUntil || undefined,
        noteId: issue.noteId || undefined,
        noteTitle: issue.noteId ? noteTitlesById.get(issue.noteId) : undefined,
        agentId,
        agent: agentsById.get(agentId ?? ""),
        sourceId: issue.sourceId || undefined,
        sourceName: issue.sourceName || undefined,
        pluginId: issue.pluginId || undefined,
        contributionId: issue.contributionId || undefined,
        defaultAgentId: issue.defaultAgentId || undefined,
        externalUrl: issue.externalUrl || undefined,
        localNote: issue.localNote || "",
        queue,
        execution,
        deadline,
        project: issue.project ?? "",
        source: issue.source,
        kind: issue.externalKind || undefined,
        remote: issue.externalState || undefined,
        reference: issue.externalRef || undefined,
        priority: issue.priority ?? "",
        createdByAgentId: issue.createdByAgentId || undefined,
        body: issue.body,
        summary: issue.summary,
        meta: issue.meta,
        updatedAt: issue.updatedAt || issue.createdAt,
      });
    }

    return mapped;
  }, [
    issuesQuery.data,
    agents,
    reminderSettings,
    noteTitlesById,
    noteList,
    nowMs,
  ]);

  const issuesById = useMemo(
    () => new Map(tasks.map((task) => [task.id, task] as const)),
    [tasks],
  );

  return {
    tasks,
    issuesById,
    drafts,
    sourceLabels,
    reminderSettings,
    loading: issuesQuery.isPending,
    failed: issuesQuery.error ? issuesQuery : undefined,
  };
}
