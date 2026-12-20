import { useQuery, type QueryClient } from "@tanstack/react-query";
import { active, clientApi } from "@/api/client";
import type {
  IssueBatchDispatchGroup,
  IssueBatchDispatchInput,
  IssueBatchDispatchItem,
  IssueBatchDispatchResult,
  TaskDispatchMode,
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

export type AppliedBatchDispatch = {
  task: BoardTask;
  agentId: string;
  chatId?: string;
  sessionId?: string;
  runId?: string;
};

export type BatchDispatchOutcome = {
  result: IssueBatchDispatchResult;
  groups: IssueBatchDispatchGroup[];
  applied: AppliedBatchDispatch[];
  skipped: Array<{ task: BoardTask; message: string }>;
};

export async function batchDispatchTasks(
  entries: ReadonlyArray<{ task: BoardTask; agentId: string }>,
  messages: { sourceRemoved: string; imagesChanged: string },
  client: QueryClient = getActiveNoteClient(),
  options?: { mode?: TaskDispatchMode; readOnly?: boolean; note?: string },
): Promise<BatchDispatchOutcome> {
  const dispatchItems: IssueBatchDispatchItem[] = [];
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
        dispatchItems.push({
          record: "note",
          taskId: task.id,
          noteId: task.noteId,
          version: saved.version,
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
    dispatchItems.push({
      record: task.record,
      taskId: task.id,
      agentId,
    });
  }

  let apiResult: IssueBatchDispatchResult = {
    dispatched: 0,
    skipped: 0,
    groups: [],
    results: [],
  };
  if (dispatchItems.length > 0) {
    apiResult = await clientApi<IssueBatchDispatchResult>(
      client,
      "/tasks/issues/batch-dispatch",
      {
        commandId: crypto.randomUUID(),
        mode: options?.mode,
        readOnly: options?.readOnly,
        note: options?.note,
        items: dispatchItems,
      } satisfies IssueBatchDispatchInput,
      "POST",
    );
    if (apiResult.dispatched > 0) {
      await Promise.all([
        client.invalidateQueries({ queryKey: ["issues"] }),
        client.invalidateQueries({ queryKey: ["overview"] }),
      ]);
    }
  }

  const applied: AppliedBatchDispatch[] = [];
  const skipped = [...preSkipped];
  for (const item of apiResult.results ?? []) {
    const entry = entryById.get(item.taskId);
    if (!entry) continue;
    if (item.outcome === "dispatched") {
      applied.push({
        task: entry.task,
        agentId: item.agentId || entry.agentId,
        chatId: item.chatId,
        sessionId: item.sessionId,
        runId: item.runId,
      });
    } else {
      skipped.push({
        task: entry.task,
        message: item.message || messages.sourceRemoved,
      });
    }
  }

  const groups = apiResult.groups ?? [];
  return {
    result: {
      dispatched: applied.length,
      skipped: skipped.length,
      groups,
      results: [
        ...preSkipped.map(({ task, message }) => ({
          taskId: task.id,
          outcome: "skipped" as const,
          message,
        })),
        ...(apiResult.results ?? []),
      ],
    },
    groups,
    applied,
    skipped,
  };
}

export async function batchDispatchTasksMultiHost(
  entries: ReadonlyArray<{ task: BoardTask; agentId: string }>,
  messages: { sourceRemoved: string; imagesChanged: string },
  resolveClient: (hostId?: string) => QueryClient,
  options?: { mode?: TaskDispatchMode; readOnly?: boolean; note?: string },
): Promise<BatchDispatchOutcome> {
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
      batchDispatchTasks(group, messages, client, options),
    ),
  );
  const groups = outcomes.flatMap((item) => item.groups);
  return {
    result: {
      dispatched: outcomes.reduce(
        (sum, item) => sum + item.result.dispatched,
        0,
      ),
      skipped: outcomes.reduce((sum, item) => sum + item.result.skipped, 0),
      groups,
      results: outcomes.flatMap((item) => item.result.results),
    },
    groups,
    applied: outcomes.flatMap((item) => item.applied),
    skipped: outcomes.flatMap((item) => item.skipped),
  };
}
