import { useQuery, type QueryClient } from "@tanstack/react-query";
import { active, clientApi } from "@/api/client";
import type {
  TaskQueueBatchInput,
  TaskQueueBatchResult,
  TaskQueueInput,
  TaskTriageAgentCapability,
  TaskTriageInput,
  TaskTriageSnapshot,
} from "@/api/types.gen";
import { getActiveNoteClient } from "./noteAsset";
import type { BoardTask } from "./taskBoardModel";
import {
  markdownToNoteDoc,
  taskBlocks,
  taskImages,
  taskNoteSchema,
  taskPrompt,
} from "./taskDocument";
import { batchChangeTaskWorkflow } from "./taskWorkflow";
import { saveTaskNote } from "./useTaskNote";

export const LAST_TRIAGE_AGENT_STORAGE_KEY = "lever:works-last-triage-agent";

export function isTriageSnapshotActive(
  snapshot: TaskTriageSnapshot | null | undefined,
): boolean {
  if (!snapshot) return false;
  return (
    active(snapshot.status) ||
    snapshot.status === "queued" ||
    snapshot.status === "paused"
  );
}

export function useTaskTriageSnapshot(visible: boolean) {
  return useQuery({
    queryKey: ["task-triage-latest"] as const,
    queryFn: ({ client, signal }) =>
      clientApi<TaskTriageSnapshot | null>(
        client,
        "/tasks/triage/latest",
        undefined,
        "GET",
        signal,
      ),
    enabled: visible,
    refetchOnWindowFocus: true,
    refetchInterval: (query) =>
      isTriageSnapshotActive(query.state.data) ? 2000 : false,
  });
}

export function useTaskTriageCapabilities(enabled: boolean) {
  return useQuery({
    queryKey: ["task-triage-capabilities"] as const,
    queryFn: ({ client, signal }) =>
      clientApi<TaskTriageAgentCapability[]>(
        client,
        "/tasks/triage/capabilities",
        undefined,
        "GET",
        signal,
      ),
    enabled,
    staleTime: 30_000,
  });
}

export async function startTaskTriage(
  input: TaskTriageInput,
  client: QueryClient = getActiveNoteClient(),
): Promise<TaskTriageSnapshot> {
  const snap = await clientApi<TaskTriageSnapshot>(
    client,
    "/tasks/triage",
    input,
    "POST",
  );
  client.setQueryData(["task-triage-latest"], snap);
  void client.invalidateQueries({ queryKey: ["overview"] });
  return snap;
}

export async function clearTaskTriage(
  client: QueryClient = getActiveNoteClient(),
): Promise<void> {
  await clientApi(client, "/tasks/triage/latest", undefined, "DELETE");
  client.setQueryData(["task-triage-latest"], null);
}

export async function stopTaskTriageRun(
  runId: string,
  client: QueryClient = getActiveNoteClient(),
): Promise<void> {
  await clientApi(client, `/runs/${runId}/stop`, undefined, "POST");
  void client.invalidateQueries({ queryKey: ["task-triage-latest"] });
}

export type AppliedBatchEnqueue = {
  task: BoardTask;
  queueId: string;
  agentId: string;
  wasUnconfirmed: boolean;
};

export type BatchEnqueueOutcome = {
  result: TaskQueueBatchResult;
  applied: AppliedBatchEnqueue[];
  skipped: Array<{ task: BoardTask; message: string }>;
};

export async function batchEnqueueTasks(
  entries: ReadonlyArray<{ task: BoardTask; agentId: string }>,
  messages: { sourceRemoved: string; imagesChanged: string },
  client: QueryClient = getActiveNoteClient(),
): Promise<BatchEnqueueOutcome> {
  const queueInputs: TaskQueueInput[] = [];
  const entryById = new Map<string, { task: BoardTask; agentId: string }>();
  const preSkipped: Array<{ task: BoardTask; message: string }> = [];
  const savedNotes = new Map<
    string,
    Awaited<ReturnType<typeof saveTaskNote>>
  >();

  for (const entry of entries) {
    const { task, agentId } = entry;
    if (!agentId || entryById.has(task.id)) continue;
    if (task.record === "automation") {
      preSkipped.push({ task, message: messages.sourceRemoved });
      continue;
    }
    const commandId = crypto.randomUUID();
    if (task.record === "note") {
      if (!task.noteId) {
        preSkipped.push({ task, message: messages.sourceRemoved });
        continue;
      }
      try {
        let saved = savedNotes.get(task.noteId);
        if (!saved) {
          saved = await saveTaskNote(task.noteId, client);
          savedNotes.set(task.noteId, saved);
        }
        const block = taskBlocks(
          taskNoteSchema.nodeFromJSON(markdownToNoteDoc(saved.markdown ?? "")),
        ).find((item) => item.id === task.id);
        if (!block?.title || block.done) {
          preSkipped.push({ task, message: messages.sourceRemoved });
          continue;
        }
        const expectedImages = task.images ?? [];
        const savedImages = taskImages(block);
        if (
          savedImages.length !== expectedImages.length ||
          savedImages.some(
            ({ path, name }, idx) =>
              path !== expectedImages[idx].path ||
              name !== expectedImages[idx].name,
          )
        ) {
          preSkipped.push({ task, message: messages.imagesChanged });
          continue;
        }
        entryById.set(task.id, entry);
        queueInputs.push({
          record: "note",
          taskId: task.id,
          noteId: task.noteId,
          version: saved.version,
          commandId,
          agentId,
          title: Array.from(block.title).slice(0, 80).join(""),
          text: taskPrompt(block),
        });
      } catch (error) {
        preSkipped.push({
          task,
          message: error instanceof Error ? error.message : String(error),
        });
      }
      continue;
    }
    entryById.set(task.id, entry);
    queueInputs.push({
      record: task.record,
      taskId: task.id,
      commandId,
      agentId,
      title: "",
      text: "",
    });
  }

  let apiResult: TaskQueueBatchResult = {
    enqueued: 0,
    skipped: 0,
    results: [],
  };
  if (queueInputs.length > 0) {
    apiResult = await clientApi<TaskQueueBatchResult>(
      client,
      "/tasks/queue/batch",
      { items: queueInputs } satisfies TaskQueueBatchInput,
      "POST",
    );
    if (apiResult.enqueued > 0) {
      await client.invalidateQueries({ queryKey: ["issues"] });
    }
  }

  const applied: AppliedBatchEnqueue[] = [];
  const skipped = [...preSkipped];
  for (const item of apiResult.results) {
    const entry = entryById.get(item.taskId);
    if (!entry) continue;
    if (item.outcome === "enqueued" && item.queueId) {
      applied.push({
        task: entry.task,
        queueId: item.queueId,
        agentId: entry.agentId,
        wasUnconfirmed: entry.task.status === "unconfirmed",
      });
    } else {
      skipped.push({
        task: entry.task,
        message: item.message || messages.sourceRemoved,
      });
    }
  }

  return {
    result: {
      enqueued: applied.length,
      skipped: skipped.length,
      results: [
        ...preSkipped.map(({ task, message }) => ({
          taskId: task.id,
          outcome: "skipped" as const,
          message,
        })),
        ...apiResult.results,
      ],
    },
    applied,
    skipped,
  };
}

export async function batchEnqueueTasksMultiHost(
  entries: ReadonlyArray<{ task: BoardTask; agentId: string }>,
  messages: { sourceRemoved: string; imagesChanged: string },
  resolveClient: (hostId?: string) => QueryClient,
): Promise<BatchEnqueueOutcome> {
  const byClient = new Map<
    QueryClient,
    Array<{ task: BoardTask; agentId: string }>
  >();
  for (const entry of entries) {
    const client = resolveClient(entry.task.hostId);
    const list = byClient.get(client);
    if (list) list.push(entry);
    else byClient.set(client, [entry]);
  }
  const outcomes = await Promise.all(
    [...byClient.entries()].map(([client, group]) =>
      batchEnqueueTasks(group, messages, client),
    ),
  );
  return {
    result: {
      enqueued: outcomes.reduce((sum, item) => sum + item.result.enqueued, 0),
      skipped: outcomes.reduce((sum, item) => sum + item.result.skipped, 0),
      results: outcomes.flatMap((item) => item.result.results),
    },
    applied: outcomes.flatMap((item) => item.applied),
    skipped: outcomes.flatMap((item) => item.skipped),
  };
}

export async function undoBatchEnqueueMultiHost(
  applied: readonly AppliedBatchEnqueue[],
  resolveClient: (hostId?: string) => QueryClient,
): Promise<{
  withdrawn: AppliedBatchEnqueue[];
  alreadyStarted: AppliedBatchEnqueue[];
}> {
  if (!applied.length) return { withdrawn: [], alreadyStarted: [] };
  const byClient = new Map<QueryClient, AppliedBatchEnqueue[]>();
  for (const entry of applied) {
    const client = resolveClient(entry.task.hostId);
    const list = byClient.get(client);
    if (list) list.push(entry);
    else byClient.set(client, [entry]);
  }
  const outcomes = await Promise.all(
    [...byClient.entries()].map(([client, group]) =>
      undoBatchEnqueue(group, client),
    ),
  );
  return {
    withdrawn: outcomes.flatMap((item) => item.withdrawn),
    alreadyStarted: outcomes.flatMap((item) => item.alreadyStarted),
  };
}

/**
 * Best-effort undo for batch enqueue:
 * 1. Withdraws still-queued items via their exact queueId (= commandId).
 * 2. Restores `accepted=0` (`unaccept`) only for withdrawn items that were
 *    originally `unconfirmed`.
 * 3. Reports any items that already left the queue (started running).
 */
export async function undoBatchEnqueue(
  applied: readonly AppliedBatchEnqueue[],
  client: QueryClient = getActiveNoteClient(),
): Promise<{
  withdrawn: AppliedBatchEnqueue[];
  alreadyStarted: AppliedBatchEnqueue[];
}> {
  if (applied.length === 0) return { withdrawn: [], alreadyStarted: [] };
  const withdrawResult = await batchChangeTaskWorkflow(
    applied.map(({ task, queueId }) => ({
      id: task.id,
      record: task.record,
      noteId: task.noteId,
      queueId,
    })),
    "withdraw",
    undefined,
    client,
  );
  const withdrawnIds = new Set(
    withdrawResult.results
      .filter((entry) => entry.outcome === "updated")
      .map((entry) => entry.id),
  );
  const withdrawn = applied.filter((entry) => withdrawnIds.has(entry.task.id));
  const alreadyStarted = applied.filter(
    (entry) => !withdrawnIds.has(entry.task.id),
  );
  const restoreUnconfirmed = withdrawn.filter(
    (entry) =>
      entry.wasUnconfirmed &&
      (entry.task.record === "workItem" || entry.task.record === "external"),
  );
  if (restoreUnconfirmed.length > 0) {
    await batchChangeTaskWorkflow(
      restoreUnconfirmed.map(({ task }) => ({
        id: task.id,
        record: task.record,
        noteId: task.noteId,
      })),
      "unaccept",
      undefined,
      client,
    );
  }
  return { withdrawn, alreadyStarted };
}
