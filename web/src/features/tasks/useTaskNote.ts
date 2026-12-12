import type { JSONContent } from "@tiptap/core";
import type { Node as ProseMirrorNode, Schema } from "@tiptap/pm/model";
import { Transform } from "@tiptap/pm/transform";
import { useEffect, useSyncExternalStore } from "react";
import { api, APIError, queryClient } from "@/api/client";
import type {
  BookmarkNoteSettings,
  TaskNote,
  TaskNoteState,
  TaskNoteSummary,
} from "@/api/types.gen";
import i18n from "@/i18n";
import {
  bookmarkNotePath,
  bookmarkNoteQuery,
  taskNotePath,
  taskNoteQuery,
  taskNotesQuery,
} from "./noteQueries";
import type { ConversationLinkAttrs } from "./ConversationLinkView";
import {
  appendBlocksToDoc,
  appendConversationBlock,
  clipEntryBlocks,
  conversationLinkParagraph,
  prependBlocksToDoc,
  rememberRecentClipNote,
  removeBlocksFromDoc,
  withSessionLink,
  type NoteClipPayload,
} from "./noteConversationLink";
import {
  markdownToNoteDoc,
  noteDocToMarkdown,
  taskBlocks,
  taskDocumentChange,
  taskNoteSchema,
} from "./taskDocument";

const maxVersionRetries = 2;
const saveDelay = 500;
const saveMaxDelay = 2_000;

// Keep the immutable document in memory and serialize it to Markdown only when dirty.
type NoteDraft = {
  base: TaskNote;
  note: TaskNote;
  doc?: ProseMirrorNode;
  dirtyDoc?: boolean;
  error?: unknown;
};
type SaveSession = {
  draft: NoteDraft;
  timer?: ReturnType<typeof setTimeout>;
  pending?: Promise<TaskNote>;
  dirtySince?: number;
  changedAt: number;
  recovery?: { draft: NoteDraft; input: Parameters<typeof createTaskNote>[0] };
};

export class TaskNoteConflict extends Error {
  constructor() {
    super("The task note contains overlapping edits");
  }
}

// Drafts outlive the editor so changing notes and opening Chat cannot lose edits.
const sessions = new Map<string, SaveSession>();
// Keep the document before IME input so only the committed edit is replayed.
const compositions = new Map<string, ProseMirrorNode>();
const listeners = new Set<() => void>();
let snapshot = new Map<string, NoteDraft>();
let summaries = new Map<string, Pick<NoteDraft, "note" | "error">>();

function publish(id: string) {
  const next = new Map(snapshot);
  const draft = sessions.get(id)?.draft;
  if (draft) next.set(id, draft);
  else next.delete(id);
  snapshot = next;
  // Editing the body should not redraw the workspace and its note sidebar.
  const previous = summaries.get(id);
  if (previous?.note !== draft?.note || previous?.error !== draft?.error) {
    summaries = new Map(summaries);
    if (draft) summaries.set(id, { note: draft.note, error: draft.error });
    else summaries.delete(id);
  }
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function useTaskDrafts() {
  return useSyncExternalStore(subscribe, () => snapshot);
}

export function useTaskDraftSummaries() {
  return useSyncExternalStore(subscribe, () => summaries);
}

async function cacheTaskNote(note: TaskNote) {
  const { queryKey } = taskNoteQuery(note.id);
  await queryClient.cancelQueries({ queryKey });
  return queryClient.setQueryData<TaskNote>(queryKey, note)!;
}

export async function createTaskNote(
  input: Pick<TaskNote, "id" | "title"> &
    Pick<Partial<TaskNote>, "project" | "markdown" | "directory">,
) {
  const created = await api<TaskNote>("/tasks/notes", input);
  await cacheTaskNote(created);
  queryClient.setQueryData<TaskNoteSummary[]>(
    taskNotesQuery.queryKey,
    (notes = []) =>
      notes.some((note) => note.id === created.id)
        ? notes
        : [
            ...notes,
            {
              id: created.id,
              title: created.title,
              state: created.state,
              directory: created.directory,
            },
          ],
  );
  return created;
}

async function flushNoteEdits(id: string) {
  if (compositions.has(id)) throw new Error(i18n.t("tasks.finishNoteInput"));
  if (sessions.has(id)) await saveTaskNote(id);
}

export async function flushTaskNoteEdits() {
  if (compositions.size) throw new Error(i18n.t("tasks.finishNoteInput"));
  await Promise.all([...sessions.keys()].map(saveTaskNote));
}

async function cacheChangedNote(note: TaskNote) {
  if (note.state !== "deleted") await cacheTaskNote(note);
  await queryClient.cancelQueries({ queryKey: taskNotesQuery.queryKey });
  const { id, title, state, directory } = note;
  queryClient.setQueryData<TaskNoteSummary[]>(
    taskNotesQuery.queryKey,
    (notes) =>
      notes?.map((item) =>
        item.id === id ? { ...item, id, title, state, directory } : item,
      ),
  );
  void queryClient.invalidateQueries({ queryKey: taskNotesQuery.queryKey });
}

export async function renameTaskNote(summary: TaskNoteSummary, title: string) {
  await flushNoteEdits(summary.id);
  const path = taskNotePath(summary.id);
  const note = await api<TaskNote>(path);
  if (title === note.title) return;
  await cacheChangedNote(
    await api<TaskNote>(
      path,
      {
        ...note,
        title,
        directory: summary.directory ?? note.directory,
        base: {
          title: note.title,
          project: note.project,
          markdown: note.markdown,
        },
      },
      "PUT",
    ),
  );
}

export async function setTaskNoteState(
  note: TaskNoteSummary,
  state: TaskNoteState,
) {
  if (note.state !== "deleted") await flushNoteEdits(note.id);
  const saved = await api<TaskNote>(
    taskNotePath(note.id),
    { state, directory: note.directory },
    "PATCH",
  );
  await cacheChangedNote(saved);
  void queryClient.invalidateQueries({ queryKey: ["issues"] });
}

async function mutateTaskNoteMarkdown(
  noteId: string,
  transform: (doc: JSONContent) => JSONContent | null,
  linkSessionId?: string,
): Promise<TaskNote | null> {
  await flushNoteEdits(noteId);
  const path = taskNotePath(noteId);
  let retries = 0;
  while (true) {
    const latest = await api<TaskNote>(path);
    const parsed = markdownToNoteDoc(latest.markdown ?? "");
    const nextDoc = transform(parsed);
    if (!nextDoc) return null;
    const nextMarkdown = noteDocToMarkdown(nextDoc);
    try {
      const saved = await api<TaskNote>(
        path,
        {
          ...latest,
          markdown: nextMarkdown,
          base: {
            title: latest.title,
            project: latest.project,
            markdown: latest.markdown,
          },
        },
        "PUT",
      );
      await cacheTaskNote(saved);
      queryClient.setQueryData<TaskNoteSummary[]>(
        taskNotesQuery.queryKey,
        (notes) =>
          notes?.map((item) => {
            if (item.id !== saved.id) return item;
            const next: TaskNoteSummary = {
              ...item,
              title: saved.title,
              project: saved.project,
              version: saved.version,
              state: saved.state,
              directory: saved.directory,
              updatedAt: Date.now(),
            };
            return linkSessionId ? withSessionLink(next, linkSessionId) : next;
          }),
      );
      void queryClient.invalidateQueries({ queryKey: taskNotesQuery.queryKey });
      return saved;
    } catch (error) {
      if (
        !(error instanceof APIError) ||
        error.code !== "task_note_version" ||
        retries >= maxVersionRetries
      )
        throw error;
      retries++;
    }
  }
}

export async function setBookmarkNote(
  noteId: string,
): Promise<BookmarkNoteSettings> {
  const saved = await api<BookmarkNoteSettings>(
    bookmarkNotePath,
    { noteId },
    "PUT",
  );
  queryClient.setQueryData(bookmarkNoteQuery.queryKey, saved);
  return saved;
}

export async function appendConversationToNote(
  noteId: string,
  target: ConversationLinkAttrs,
  options: { remark?: string; asTask?: boolean } = {},
): Promise<TaskNote> {
  const taskId = options.asTask ? crypto.randomUUID() : undefined;
  const saved = await mutateTaskNoteMarkdown(
    noteId,
    (doc) =>
      appendConversationBlock(doc, target, {
        remark: options.remark,
        taskId,
      }),
    target.id,
  );
  return saved!;
}

export async function saveClipToNote(
  noteId: string,
  clip: NoteClipPayload,
  options: {
    remark?: string;
    asTask?: boolean;
    position?: "prepend" | "append";
  } = {},
): Promise<{ note: TaskNote; insertedBlocks: JSONContent[] }> {
  const taskId = options.asTask ? crypto.randomUUID() : undefined;
  const insertedBlocks = clipEntryBlocks(clip, {
    remark: options.remark,
    taskId,
  });
  const saved = await mutateTaskNoteMarkdown(
    noteId,
    (doc) =>
      options.position === "prepend"
        ? prependBlocksToDoc(doc, insertedBlocks)
        : appendBlocksToDoc(doc, insertedBlocks),
    clip.conversation.id,
  );
  rememberRecentClipNote(saved!.id);
  return { note: saved!, insertedBlocks };
}

export async function createNoteWithClip(
  title: string,
  clip: NoteClipPayload,
  options: { remark?: string; asTask?: boolean } = {},
): Promise<{ note: TaskNote; insertedBlocks: JSONContent[] }> {
  const taskId = options.asTask ? crypto.randomUUID() : undefined;
  const insertedBlocks = clipEntryBlocks(clip, {
    remark: options.remark,
    taskId,
  });
  const created = await createTaskNote({
    id: crypto.randomUUID(),
    title: title.trim(),
    markdown: noteDocToMarkdown({ type: "doc", content: insertedBlocks }),
  });
  queryClient.setQueryData<TaskNoteSummary[]>(
    taskNotesQuery.queryKey,
    (notes) =>
      notes?.map((item) =>
        item.id === created.id
          ? withSessionLink(
              { ...item, updatedAt: Date.now() },
              clip.conversation.id,
            )
          : item,
      ),
  );
  void queryClient.invalidateQueries({ queryKey: taskNotesQuery.queryKey });
  rememberRecentClipNote(created.id);
  return { note: created, insertedBlocks };
}

export async function saveClipToDefaultNote(
  clip: NoteClipPayload,
  defaultTitle: string,
): Promise<{ note: TaskNote; insertedBlocks: JSONContent[]; created: boolean }> {
  const [setting, notes] = await Promise.all([
    queryClient.fetchQuery({ ...bookmarkNoteQuery, staleTime: 0 }),
    queryClient.fetchQuery({ ...taskNotesQuery, staleTime: 0 }),
  ]);
  const target = setting.noteId
    ? notes.find(
        (item) =>
          item.id === setting.noteId &&
          item.state === "active" &&
          !item.conflict,
      )
    : undefined;
  if (target) {
    const { note, insertedBlocks } = await saveClipToNote(target.id, clip, {
      position: "prepend",
    });
    return { note, insertedBlocks, created: false };
  }
  const { note, insertedBlocks } = await createNoteWithClip(defaultTitle, clip);
  await setBookmarkNote(note.id);
  return { note, insertedBlocks, created: true };
}

export async function moveClipBetweenNotes(
  fromNoteId: string,
  previousBlocks: readonly JSONContent[],
  destination: { kind: "note"; id: string } | { kind: "create"; title: string },
  clip: NoteClipPayload,
  options: { remark?: string; asTask?: boolean } = {},
): Promise<{ note: TaskNote; insertedBlocks: JSONContent[]; removed: boolean }> {
  const result =
    destination.kind === "create"
      ? await createNoteWithClip(destination.title, clip, options)
      : await saveClipToNote(destination.id, clip, {
          ...options,
          position: "append",
        });
  let removed = false;
  if (result.note.id !== fromNoteId && previousBlocks.length > 0) {
    const normalizedPreviousBlocks = markdownToNoteDoc(
      noteDocToMarkdown({ type: "doc", content: [...previousBlocks] }),
    ).content ?? [];
    try {
      const updated = await mutateTaskNoteMarkdown(fromNoteId, (doc) => {
        let next = removeBlocksFromDoc(doc, previousBlocks);
        if (!next.removed && normalizedPreviousBlocks.length > 0) {
          next = removeBlocksFromDoc(doc, normalizedPreviousBlocks);
        }
        if (!next.removed) return null;
        removed = true;
        return next.doc;
      });
      if (updated) removed = true;
    } catch {
      // Destination already contains the clip; keep best-effort cleanup safe.
    }
  }
  return { ...result, removed };
}

export async function createNoteWithConversation(
  title: string,
  target: ConversationLinkAttrs,
  options: { remark?: string; asTask?: boolean } = {},
): Promise<TaskNote> {
  const taskId = options.asTask ? crypto.randomUUID() : undefined;
  const created = await createTaskNote({
    id: crypto.randomUUID(),
    title: title.trim(),
    markdown: noteDocToMarkdown({
      type: "doc",
      content: [
        conversationLinkParagraph(target, { remark: options.remark, taskId }),
      ],
    }),
  });
  queryClient.setQueryData<TaskNoteSummary[]>(
    taskNotesQuery.queryKey,
    (notes) =>
      notes?.map((item) =>
        item.id === created.id
          ? withSessionLink({ ...item, updatedAt: Date.now() }, target.id)
          : item,
      ),
  );
  void queryClient.invalidateQueries({ queryKey: taskNotesQuery.queryKey });
  return created;
}

// Cache parsed ProseMirror documents against immutable TaskNote responses so
// switching views or receiving unchanged ACKs avoids redundant Remark parsing.
const parsedDocuments = new WeakMap<TaskNote, ProseMirrorNode>();

export function noteDraftDocument(
  draft: NoteDraft,
  schema: Schema = taskNoteSchema,
) {
  const cached = parsedDocuments.get(draft.note);
  const doc = draft.doc ?? cached;
  if (doc?.type.schema === schema) return doc;
  const parsed = schema.nodeFromJSON(
    doc?.toJSON() ?? markdownToNoteDoc(draft.note.markdown ?? ""),
  );
  if (!draft.doc) parsedDocuments.set(draft.note, parsed);
  return parsed;
}

function rebaseDisjointDoc(
  base: ProseMirrorNode,
  local: ProseMirrorNode,
  latest: ProseMirrorNode,
): ProseMirrorNode | null {
  if (local.eq(latest)) return latest;
  if (base.eq(local)) return latest;
  if (base.eq(latest)) return local;
  const edit = taskDocumentChange(base, local);
  if (!edit) return latest;
  const external = taskDocumentChange(base, latest);
  if (!external) return local;
  if (edit.from === external.from) return null;
  let candidate: ProseMirrorNode | null = null;
  if (edit.to <= external.from) candidate = edit.apply(latest).doc;
  else if (external.to <= edit.from) {
    const mapped = edit.map(external.getMap());
    candidate = mapped?.apply(latest).doc ?? null;
  }
  if (!candidate) return null;
  const seen = new Set<string>();
  for (const block of taskBlocks(candidate)) {
    if (!block.id) continue;
    if (seen.has(block.id)) return null;
    seen.add(block.id);
  }
  return candidate;
}

export function taskNoteSnapshot(fallback: TaskNote): NoteDraft {
  const saved =
    queryClient.getQueryData<TaskNote>(taskNoteQuery(fallback.id).queryKey) ??
    fallback;
  return sessions.get(fallback.id)?.draft ?? { base: saved, note: saved };
}

export function saveTaskNote(id: string): Promise<TaskNote> {
  return persistTaskNote(id, true);
}

function scheduleTaskNote(id: string, session: SaveSession) {
  clearTimeout(session.timer);
  if (
    session.pending ||
    session.draft.error ||
    session.dirtySince === undefined
  )
    return;
  const now = Date.now();
  // Quiet.md: save after 500ms idle, at most 2s after the oldest unsaved edit.
  const delay = Math.max(
    0,
    Math.min(
      session.changedAt + saveDelay - now,
      session.dirtySince + saveMaxDelay - now,
    ),
  );
  session.timer = setTimeout(
    () => void persistTaskNote(id, false).catch(() => {}),
    delay,
  );
}

function persistTaskNote(id: string, flush: boolean): Promise<TaskNote> {
  const session = sessions.get(id);
  if (!session) return queryClient.ensureQueryData(taskNoteQuery(id));
  if (session.draft.error instanceof TaskNoteConflict)
    return Promise.reject(session.draft.error);
  clearTimeout(session.timer);
  if (session.pending)
    return flush
      ? session.pending.then(() => saveTaskNote(id))
      : session.pending;
  session.pending = (async () => {
    try {
      if (session.draft.error) {
        session.draft = { ...session.draft, error: undefined };
        publish(id);
      }
      while (true) {
        const current = session.draft;
        session.dirtySince = undefined;
        // Clean-save guard: only serialize ProseMirror back to Markdown when the
        // document itself was edited, keeping untouched Markdown byte-identical.
        const markdown =
          current.dirtyDoc && current.doc
            ? noteDocToMarkdown(current.doc.toJSON())
            : current.note.markdown;
        const input: TaskNote = {
          ...current.note,
          markdown,
          version: current.base.version,
          base: {
            title: current.base.title,
            project: current.base.project,
            markdown: current.base.markdown,
          },
        };
        let saved: TaskNote;
        try {
          saved = await api<TaskNote>(taskNotePath(id), input, "PUT");
        } catch (error) {
          if (error instanceof APIError && error.code === "task_note_version") {
            throw new TaskNoteConflict();
          }
          throw error;
        }
        const cached = await cacheTaskNote(saved);
        if (current.doc && !saved.merged) {
          parsedDocuments.set(cached, current.doc);
        }
        if (current === session.draft) {
          sessions.delete(id);
          publish(id);
          return saved;
        }
        // Advance the baseline while preserving newer edits made during the request.
        const nextTitle =
          session.draft.note.title === current.note.title
            ? saved.title
            : session.draft.note.title;
        const nextProject =
          session.draft.note.project === current.note.project
            ? saved.project
            : session.draft.note.project;
        let nextDoc = session.draft.doc;
        let nextDirtyDoc = session.draft.dirtyDoc;
        let nextError = session.draft.error;

        if (saved.merged) {
          const schema =
            session.draft.doc?.type.schema ??
            current.doc?.type.schema ??
            taskNoteSchema;
          const mergedDoc = schema.nodeFromJSON(
            markdownToNoteDoc(saved.markdown ?? ""),
          );
          parsedDocuments.set(cached, mergedDoc);
          if (!session.draft.dirtyDoc || session.draft.doc === current.doc) {
            nextDoc = mergedDoc;
            nextDirtyDoc = false;
          } else if (current.doc && session.draft.doc) {
            const rebased = rebaseDisjointDoc(
              current.doc,
              session.draft.doc,
              mergedDoc,
            );
            if (rebased) {
              nextDoc = rebased;
              nextDirtyDoc = true;
            } else {
              nextError = new TaskNoteConflict();
            }
          }
        }

        session.draft = {
          ...session.draft,
          base: saved,
          note: {
            ...saved,
            title: nextTitle,
            project: nextProject,
          },
          doc: nextDoc,
          dirtyDoc: nextDirtyDoc,
          error: nextError,
        };
        publish(id);
        if (session.draft.error instanceof TaskNoteConflict)
          throw session.draft.error;
        // An acknowledgement must not turn continuous typing into a write loop.
        // Autosave schedules newer edits normally; explicit flushes drain them.
        if (!flush) return saved;
      }
    } catch (error) {
      session.draft = { ...session.draft, error };
      session.dirtySince ??= Date.now();
      publish(id);
      throw error;
    } finally {
      session.pending = undefined;
      if (sessions.get(id) === session) scheduleTaskNote(id, session);
    }
  })();
  return session.pending;
}

export function changeTaskNote(
  base: TaskNote,
  fields: Partial<Pick<TaskNote, "title" | "project">>,
) {
  const draft = sessions.get(base.id)?.draft ?? { base, note: base };
  queueTaskDraft({ ...draft, note: { ...draft.note, ...fields } });
}

function queueTaskDraft(draft: NoteDraft) {
  const { id } = draft.note;
  let session = sessions.get(id);
  const now = Date.now();
  if (!session) {
    session = { draft, changedAt: now };
    sessions.set(id, session);
  } else session.draft = draft;
  session.dirtySince ??= now;
  session.changedAt = now;
  scheduleTaskNote(id, session);
  publish(id);
}

export function changeTaskNoteDocument(
  note: TaskNote,
  before: ProseMirrorNode,
  after: ProseMirrorNode,
) {
  const draft = taskNoteSnapshot(note);
  const current = noteDraftDocument(draft, before.type.schema);
  const doc = current.eq(before)
    ? after
    : rebaseDisjointDoc(before, after, current);
  if (doc?.eq(current)) return;
  queueTaskDraft(
    doc
      ? { ...draft, doc, dirtyDoc: true }
      : { ...draft, doc: after, dirtyDoc: true, error: new TaskNoteConflict() },
  );
}

export function markTaskNoteComposing(id: string, before: ProseMirrorNode) {
  if (!compositions.has(id)) compositions.set(id, before);
}

export function finishTaskNoteComposition(
  note: TaskNote,
  after?: ProseMirrorNode,
) {
  const before = compositions.get(note.id);
  compositions.delete(note.id);
  if (before && after && !before.eq(after))
    changeTaskNoteDocument(note, before, after);
}

export async function recoverTaskNote(id: string, title: string) {
  const session = sessions.get(id);
  if (!session || !(session.draft.error instanceof TaskNoteConflict)) return;
  const current = session.draft;
  if (session.recovery?.draft !== current) {
    const doc = noteDraftDocument(current);
    const tr = new Transform(doc);
    for (const task of taskBlocks(doc)) {
      if (!task.id) continue;
      tr.setNodeMarkup(task.pos, undefined, {
        ...task.paragraph.attrs,
        taskId: crypto.randomUUID(),
        done: false,
      });
    }
    session.recovery = {
      draft: current,
      input: {
        id: crypto.randomUUID(),
        title,
        project: current.note.project,
        markdown: noteDocToMarkdown(tr.doc.toJSON()),
      },
    };
  }
  const { input } = session.recovery;
  const latest = await api<TaskNote>(taskNotePath(id));
  await cacheTaskNote(latest);
  const copy = await createTaskNote(input);
  if (current === sessions.get(id)?.draft) {
    sessions.delete(id);
    publish(id);
  }
  return copy;
}

export function useUnsavedTaskWarning() {
  useEffect(() => {
    const flush = () => {
      for (const id of sessions.keys()) void saveTaskNote(id).catch(() => {});
    };
    const hide = () => {
      if (document.visibilityState === "hidden") flush();
    };
    const warn = (event: BeforeUnloadEvent) => {
      if (!sessions.size && !compositions.size) return;
      flush();
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("blur", flush);
    document.addEventListener("visibilitychange", hide);
    window.addEventListener("beforeunload", warn);
    return () => {
      window.removeEventListener("blur", flush);
      document.removeEventListener("visibilitychange", hide);
      window.removeEventListener("beforeunload", warn);
    };
  }, []);
}
