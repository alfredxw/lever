import { useRef } from "react";
import type { QueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { clientApi } from "@/api/client";
import { useHost, useHostRegistry, type HostId } from "@/api/hostContext";
import type {
  Agent,
  ExternalTaskDispatch,
  IssueDispatchInput,
  IssueDispatchResult,
  NoteHandover,
  Selection,
  TaskLocation,
} from "@/api/types.gen";
import type { NoteAsset } from "./noteAsset";
import {
  markdownToNoteDoc,
  taskBlocks,
  taskImages,
  taskNoteSchema,
  taskPrompt,
} from "./taskDocument";
import { saveTaskNote } from "./useTaskNote";

export type TaskTarget = TaskLocation & { id: string; hostId?: HostId };

export type TaskDispatchTarget = TaskTarget & {
  title: string;
  agentId?: string;
  sourceId?: string;
  defaultAgentId?: string;
  images?: NoteAsset[];
};

export type TaskDispatchOptions = Omit<ExternalTaskDispatch, "commandId">;

function stripPermission({
  provider,
  model,
  effort,
  fast,
  speed,
}: Selection): Selection {
  return { provider, model, effort, fast, ...(speed ? { speed } : {}) };
}

export async function resolveTaskSelection(
  _agent: Agent | undefined,
  _cwd: string,
  explicit?: Selection,
): Promise<Selection | undefined> {
  if (explicit) return stripPermission(explicit);
  return undefined;
}

import { taskDispatchAgent } from "./noteDocumentCore";
export { taskDispatchAgent };

export function noteHandoverQuery(id: string) {
  return {
    queryKey: ["note-handover", id] as const,
    queryFn: ({ client, signal }: { client: QueryClient; signal: AbortSignal }) =>
      clientApi<NoteHandover>(
        client,
        `/tasks/notes/${id}/handover`,
        undefined,
        "GET",
        signal,
      ),
  };
}

export function useTaskDispatch() {
  const { t } = useTranslation();
  const fallbackHost = useHost();
  const registry = useHostRegistry();
  const submissions = useRef(
    new Map<string, { payload: string; commandId: string }>(),
  );

  return async function dispatch(
    {
      id,
      hostId,
      noteId,
      record,
      images = [],
    }: TaskTarget & Pick<TaskDispatchTarget, "images">,
    options: TaskDispatchOptions,
  ) {
    if (record === "automation") throw new Error(t("tasks.sourceRemoved"));
    const host = (hostId && registry.getHost(hostId)) || fallbackHost;
    const subKey = `${host.id}:${id}`;

    let notePayload:
      | Pick<IssueDispatchInput, "noteId" | "version" | "title" | "text">
      | undefined;

    if (record === "note") {
      if (!noteId) throw new Error(t("tasks.sourceRemoved"));
      const saved = await saveTaskNote(noteId, host.client);
      const task = taskBlocks(
        taskNoteSchema.nodeFromJSON(markdownToNoteDoc(saved.markdown ?? "")),
      ).find((block) => block.id === id);
      if (!task?.title || task.done) throw new Error(t("tasks.sourceRemoved"));
      if (images.length > 0) {
        const savedImages = taskImages(task);
        if (
          savedImages.length !== images.length ||
          savedImages.some(
            ({ path, name }, i) =>
              path !== images[i].path || name !== images[i].name,
          )
        ) {
          throw new Error(t("tasks.dispatchImagesChanged"));
        }
      }
      notePayload = {
        noteId,
        version: saved.version,
        title: Array.from(task.title.trim()).slice(0, 80).join(""),
        text: taskPrompt(task),
      };
    }

    const selection = options.selection
      ? stripPermission(options.selection)
      : undefined;
    const { selection: _ignored, ...rest } = options;
    const input: Omit<IssueDispatchInput, "commandId"> = {
      ...(notePayload
        ? {
            noteId: notePayload.noteId,
            version: notePayload.version,
            title: notePayload.title,
            text: notePayload.text,
          }
        : {}),
      ...rest,
      ...(selection ? { selection } : {}),
      immediate: false,
    };

    const payload = JSON.stringify(input);
    let submission = submissions.current.get(subKey);
    if (submission?.payload !== payload) {
      submission = { payload, commandId: crypto.randomUUID() };
      submissions.current.set(subKey, submission);
    }

    try {
      await host.api<IssueDispatchResult>(`/tasks/issues/${id}/dispatch`, {
        ...input,
        commandId: submission.commandId,
      } satisfies IssueDispatchInput);
      if (submissions.current.get(subKey) === submission) {
        submissions.current.delete(subKey);
      }
    } finally {
      await host.client.invalidateQueries({ queryKey: ["issues"] });
    }
  };
}
