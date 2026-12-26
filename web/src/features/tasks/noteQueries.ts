import { queryOptions, type QueryClient } from "@tanstack/react-query";
import { clientApi, getClientPeer, localQueryClient } from "@/api/client";
import type {
  BookmarkNoteSettings,
  DraftNoteSettings,
  TaskNote,
  TaskNotesDirectory,
  TaskNoteSummary,
} from "@/api/types.gen";

export const selectedTaskNoteKey = "lever:task-note";

export function encodeSelectedTaskNote(hostId: string, noteId: string): string {
  return noteId ? `${hostId}::${noteId}` : "";
}

export function decodeSelectedTaskNote(
  raw: string | null | undefined,
  defaultHostId = "local",
): { hostId: string; noteId: string } {
  const value = raw ?? "";
  const sep = value.indexOf("::");
  if (sep > 0) {
    return { hostId: value.slice(0, sep), noteId: value.slice(sep + 2) };
  }
  return { hostId: defaultHostId, noteId: value };
}

export function readSelectedTaskNoteId(
  hostId = "local",
  raw: string | null = typeof localStorage !== "undefined"
    ? localStorage.getItem(selectedTaskNoteKey)
    : null,
): string {
  const decoded = decodeSelectedTaskNote(raw, hostId);
  return decoded.hostId === hostId ? decoded.noteId : "";
}
export const taskNotePath = (id: string) => "/tasks/notes/" + id;
export const taskNotesDirectoryPath = "/tasks/notes-directory";
export const bookmarkNotePath = "/tasks/notes/bookmark";
export const draftNotePath = "/tasks/notes/draft";

export const bookmarkNoteQuery = queryOptions({
  queryKey: ["task-bookmark-note"],
  queryFn: ({ client, signal }) =>
    clientApi<BookmarkNoteSettings>(
      client,
      bookmarkNotePath,
      undefined,
      "GET",
      signal,
    ),
});

export const draftNoteQuery = queryOptions({
  queryKey: ["task-draft-note"],
  queryFn: ({ client, signal }) =>
    clientApi<DraftNoteSettings>(
      client,
      draftNotePath,
      undefined,
      "GET",
      signal,
    ),
});

export const taskNotesDirectoryQuery = queryOptions({
  queryKey: ["task-notes-directory"],
  queryFn: ({ client, signal }) =>
    clientApi<TaskNotesDirectory>(
      client,
      taskNotesDirectoryPath,
      undefined,
      "GET",
      signal,
    ),
});

export const taskNotesQuery = queryOptions({
  queryKey: ["task-notes"],
  staleTime: 60_000,
  queryFn: ({ client, signal }) =>
    clientApi<TaskNoteSummary[]>(client, "/tasks/notes", undefined, "GET", signal),
  refetchOnWindowFocus: true,
});

export const taskNoteQuery = (id: string) =>
  queryOptions({
    queryKey: ["task-note", id],
    queryFn: ({ client, signal }) =>
      clientApi<TaskNote>(client, taskNotePath(id), undefined, "GET", signal),
    refetchOnWindowFocus: "always",
  });

export function resolveTaskNoteId(
  notes: readonly TaskNoteSummary[] | undefined,
  selected: string,
  hasDraft = false,
) {
  const note = notes?.find(({ id }) => id === selected);
  if (selected && note?.state !== "deleted" && (note || hasDraft))
    return selected;
  const active = notes?.filter(({ state }) => state === "active");
  return active?.find(({ conflict }) => !conflict)?.id ?? active?.[0]?.id ?? "";
}

export async function prefetchTaskNotes(
  client: QueryClient = localQueryClient,
) {
  const notes = await client.fetchQuery(taskNotesQuery);
  const hostId = getClientPeer(client)?.nodeId ?? "local";
  const id = resolveTaskNoteId(notes, readSelectedTaskNoteId(hostId));
  if (id) await client.prefetchQuery(taskNoteQuery(id));
}
