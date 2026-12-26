import type { ComponentProps, Ref } from "react";
import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { APIError } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { TaskNoteSummary } from "@/api/types.gen";
import { ErrorNotice, Loading } from "@/components/common";
import { taskNoteQuery } from "./noteQueries";
import {
  TaskNotesEmpty,
  type NoteArchiveGroup,
  type NoteEmptyReadOnlyReason,
} from "./TaskNotesEmpty";
import { TaskNoteView } from "./TaskNoteView";
import { useTaskDraftSummaries } from "./useTaskNote";

export function TaskNotePane({
  id,
  notes,
  canCreate = true,
  readOnlyReason,
  createTriggerRef,
  onCreateNote,
  onRevealGroup,
  ...props
}: Omit<
  ComponentProps<typeof TaskNoteView>,
  "note" | "saveError" | "library"
> & {
  id: string;
  notes: UseQueryResult<TaskNoteSummary[]>;
  canCreate?: boolean;
  readOnlyReason?: NoteEmptyReadOnlyReason;
  createTriggerRef?: Ref<HTMLButtonElement>;
  onCreateNote?: (trigger: HTMLButtonElement) => void;
  onRevealGroup?: (state: NoteArchiveGroup) => void;
}) {
  const { t } = useTranslation();
  const host = useHost();
  const note = useQuery({
    ...taskNoteQuery(id),
    enabled: props.visible && !!id,
  });
  const draft = useTaskDraftSummaries(host.client).get(id);
  const current = draft?.note ?? note.data;
  const conflict = notes.data?.find((item) => item.id === id)?.conflict;
  const localize = (error: Error) =>
    error instanceof APIError && error.code === "task_notes_unavailable"
      ? t("tasks.notesDirectoryUnavailable")
      : error;
  const archivedCount = (notes.data ?? []).filter(
    (item) => item.state === "archived",
  ).length;
  const deletedCount = (notes.data ?? []).filter(
    (item) => item.state === "deleted",
  ).length;
  return (
    <>
      {notes.error && (notes.data || !draft) && (
        <ErrorNotice
          error={localize(notes.error)}
          retry={() => void notes.refetch()}
        />
      )}
      {notes.isPending && readOnlyReason !== "offline" ? (
        <Loading />
      ) : notes.error && !notes.data && !draft ? null : conflict && !draft ? (
        <ErrorNotice error={conflict} retry={() => void notes.refetch()} />
      ) : current ? (
        <TaskNoteView
          key={`${host.id}:${id}`}
          {...props}
          note={current}
          library={notes.data ?? []}
          saveError={draft?.error ?? conflict}
        />
      ) : note.error ? (
        <ErrorNotice
          error={localize(note.error)}
          retry={() => void note.refetch()}
        />
      ) : id ? (
        <Loading />
      ) : (
        <TaskNotesEmpty
          canCreate={canCreate}
          readOnlyReason={readOnlyReason}
          archivedCount={archivedCount}
          deletedCount={deletedCount}
          createTriggerRef={createTriggerRef}
          onCreateNote={onCreateNote}
          onOpenNote={props.onOpenNote}
          onRevealGroup={onRevealGroup}
        />
      )}
    </>
  );
}
