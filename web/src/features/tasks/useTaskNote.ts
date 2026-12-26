import type { JSONContent } from "@tiptap/core";
import type { Node as ProseMirrorNode, Schema } from "@tiptap/pm/model";
import { Transform } from "@tiptap/pm/transform";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useSyncExternalStore } from "react";
import { registerNoteDraftLifecycle } from "@/api/noteDraftLifecycle";
import { APIError, clientApi, localQueryClient } from "@/api/client";
import type {
  BookmarkNoteSettings,
  DraftNoteSettings,
  MessageQuote,
  TaskNote,
  TaskNoteState,
  TaskNoteSummary,
} from "@/api/types.gen";
import i18n from "@/i18n";
import {
  bookmarkNotePath,
  bookmarkNoteQuery,
  draftNotePath,
  draftNoteQuery,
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
  buildNoteInputDraftBlocks,
  prependDraftEntryToDoc,
  removeDraftEntryFromDoc,
  type NoteDraftAsset,
  type NoteDraftOrigin,
} from "./noteInputDrafts";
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
  client: QueryClient;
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

type ClientDraftStore = {
  // Drafts outlive the editor so changing notes and opening Chat cannot lose edits.
  sessions: Map<string, SaveSession>;
  // Keep the document before IME input so only the committed edit is replayed.
  compositions: Map<string, ProseMirrorNode>;
  snapshot: Map<string, NoteDraft>;
  summaries: Map<string, Pick<NoteDraft, "note" | "error">>;
  listeners: Set<() => void>;
  summaryListeners: Set<() => void>;
};

const clientStores = new WeakMap<QueryClient, ClientDraftStore>();
const dirtyClients = new Set<QueryClient>();
const anySummaryListeners = new Set<() => void>();
let allSummariesVersion = 0;

function subscribeAnySummary(listener: () => void) {
  anySummaryListeners.add(listener);
  return () => {
    anySummaryListeners.delete(listener);
  };
}

function getAllSummariesVersion() {
  return allSummariesVersion;
}

function getClientStore(client: QueryClient): ClientDraftStore {
  let store = clientStores.get(client);
  if (!store) {
    store = {
      sessions: new Map(),
      compositions: new Map(),
      snapshot: new Map(),
      summaries: new Map(),
      listeners: new Set(),
      summaryListeners: new Set(),
    };
    clientStores.set(client, store);
  }
  return store;
}

function syncDirtyClient(client: QueryClient, store: ClientDraftStore) {
  if (store.sessions.size > 0 || store.compositions.size > 0) {
    dirtyClients.add(client);
  } else {
    dirtyClients.delete(client);
  }
}

function publish(client: QueryClient, id: string) {
  const store = getClientStore(client);
  const next = new Map(store.snapshot);
  const draft = store.sessions.get(id)?.draft;
  if (draft) next.set(id, draft);
  else next.delete(id);
  store.snapshot = next;
  // Editing the body should not redraw the workspace and its note sidebar.
  const previous = store.summaries.get(id);
  let summaryChanged = false;
  if (previous?.note !== draft?.note || previous?.error !== draft?.error) {
    summaryChanged = true;
    store.summaries = new Map(store.summaries);
    if (draft) store.summaries.set(id, { note: draft.note, error: draft.error });
    else store.summaries.delete(id);
  }
  syncDirtyClient(client, store);
  for (const listener of store.listeners) listener();
  if (summaryChanged) {
    allSummariesVersion += 1;
    for (const listener of store.summaryListeners) listener();
    for (const listener of anySummaryListeners) listener();
  }
}

export function clearClientNoteDrafts(client: QueryClient): void {
  const store = clientStores.get(client);
  dirtyClients.delete(client);
  if (!store) return;
  for (const session of store.sessions.values()) {
    clearTimeout(session.timer);
  }
  const hadSnapshot = store.snapshot.size > 0;
  const hadSummaries = store.summaries.size > 0;
  store.sessions.clear();
  store.compositions.clear();
  if (hadSnapshot) store.snapshot = new Map();
  if (hadSummaries) store.summaries = new Map();
  if (hadSnapshot) {
    for (const listener of store.listeners) listener();
  }
  if (hadSummaries) {
    allSummariesVersion += 1;
    for (const listener of store.summaryListeners) listener();
    for (const listener of anySummaryListeners) listener();
  }
}

export function getTaskDraft(
  client: QueryClient,
  id: string,
): NoteDraft | undefined {
  return clientStores.get(client)?.snapshot.get(id);
}

export function useTaskDraftsVersion() {
  return useSyncExternalStore(subscribeAnySummary, getAllSummariesVersion);
}

export function useTaskDrafts(client?: QueryClient) {
  const contextClient = useQueryClient();
  const targetClient = client ?? contextClient;
  const subscribeClient = useCallback(
    (listener: () => void) => {
      const store = getClientStore(targetClient);
      store.listeners.add(listener);
      return () => store.listeners.delete(listener);
    },
    [targetClient],
  );
  const getSnapshot = useCallback(
    () => getClientStore(targetClient).snapshot,
    [targetClient],
  );
  return useSyncExternalStore(subscribeClient, getSnapshot);
}

export function useTaskDraftSummaries(client?: QueryClient) {
  const contextClient = useQueryClient();
  const targetClient = client ?? contextClient;
  const subscribeClient = useCallback(
    (listener: () => void) => {
      const store = getClientStore(targetClient);
      store.summaryListeners.add(listener);
      return () => store.summaryListeners.delete(listener);
    },
    [targetClient],
  );
  const getSnapshot = useCallback(
    () => getClientStore(targetClient).summaries,
    [targetClient],
  );
  return useSyncExternalStore(subscribeClient, getSnapshot);
}

async function cacheTaskNote(
  note: TaskNote,
  client: QueryClient = localQueryClient,
) {
  const { queryKey } = taskNoteQuery(note.id);
  await client.cancelQueries({ queryKey });
  return client.setQueryData<TaskNote>(queryKey, note)!;
}

export async function createTaskNote(
  input: Pick<TaskNote, "id" | "title"> &
    Pick<Partial<TaskNote>, "project" | "markdown" | "directory">,
  client: QueryClient = localQueryClient,
) {
  const created = await clientApi<TaskNote>(client, "/tasks/notes", input);
  await cacheTaskNote(created, client);
  client.setQueryData<TaskNoteSummary[]>(
    taskNotesQuery.queryKey,
    (notes = []) =>
      notes.some((note) => note.id === created.id)
        ? notes
        : [
            ...notes,
            {
              id: created.id,
              title: created.title,
              project: created.project,
              state: created.state,
              directory: created.directory,
            },
          ],
  );
  return created;
}

export async function flushNoteEdits(
  id: string,
  client: QueryClient = localQueryClient,
) {
  const store = clientStores.get(client);
  if (!store) return;
  if (store.compositions.has(id)) throw new Error(i18n.t("tasks.finishNoteInput"));
  if (store.sessions.has(id)) await saveTaskNote(id, client);
}

export async function flushTaskNoteEdits(
  client: QueryClient = localQueryClient,
) {
  const store = clientStores.get(client);
  if (!store) return;
  if (store.compositions.size) throw new Error(i18n.t("tasks.finishNoteInput"));
  await Promise.all(
    [...store.sessions.keys()].map((id) => saveTaskNote(id, client)),
  );
}

async function cacheChangedNote(
  note: TaskNote,
  client: QueryClient = localQueryClient,
) {
  if (note.state !== "deleted") await cacheTaskNote(note, client);
  await client.cancelQueries({ queryKey: taskNotesQuery.queryKey });
  const { id, title, project, state, directory } = note;
  client.setQueryData<TaskNoteSummary[]>(
    taskNotesQuery.queryKey,
    (notes) =>
      notes?.map((item) =>
        item.id === id
          ? { ...item, id, title, project, state, directory }
          : item,
      ),
  );
  void client.invalidateQueries({ queryKey: taskNotesQuery.queryKey });
}

export async function setTaskNoteProject(
  summary: TaskNoteSummary,
  project: string,
  client: QueryClient = localQueryClient,
) {
  await flushNoteEdits(summary.id, client);
  const path = taskNotePath(summary.id);
  const note = await clientApi<TaskNote>(client, path);
  const clean = project.trim();
  if (clean === (note.project ?? "").trim()) return note;
  const saved = await clientApi<TaskNote>(
    client,
    path,
    {
      ...note,
      project: clean,
      directory: summary.directory ?? note.directory,
      base: {
        title: note.title,
        project: note.project,
        markdown: note.markdown,
      },
    },
    "PUT",
  );
  await cacheChangedNote(saved, client);
  void client.invalidateQueries({ queryKey: ["issues"] });
  return saved;
}

export async function renameTaskNote(
  summary: TaskNoteSummary,
  title: string,
  client: QueryClient = localQueryClient,
) {
  await flushNoteEdits(summary.id, client);
  const path = taskNotePath(summary.id);
  const note = await clientApi<TaskNote>(client, path);
  if (title === note.title) return;
  await cacheChangedNote(
    await clientApi<TaskNote>(
      client,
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
    client,
  );
}

export async function setTaskNoteState(
  note: TaskNoteSummary,
  state: TaskNoteState,
  client: QueryClient = localQueryClient,
) {
  if (note.state !== "deleted") await flushNoteEdits(note.id, client);
  const saved = await clientApi<TaskNote>(
    client,
    taskNotePath(note.id),
    { state, directory: note.directory },
    "PATCH",
  );
  await cacheChangedNote(saved, client);
  void client.invalidateQueries({ queryKey: ["issues"] });
}

async function mutateTaskNoteMarkdown(
  noteId: string,
  transform: (doc: JSONContent) => JSONContent | null,
  linkSessionId?: string,
  client: QueryClient = localQueryClient,
): Promise<TaskNote | null> {
  await flushNoteEdits(noteId, client);
  const path = taskNotePath(noteId);
  let retries = 0;
  while (true) {
    const latest = await clientApi<TaskNote>(client, path);
    const parsed = markdownToNoteDoc(latest.markdown ?? "");
    const nextDoc = transform(parsed);
    if (!nextDoc) return null;
    const nextMarkdown = noteDocToMarkdown(nextDoc);
    try {
      const saved = await clientApi<TaskNote>(
        client,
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
      await cacheTaskNote(saved, client);
      client.setQueryData<TaskNoteSummary[]>(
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
      void client.invalidateQueries({ queryKey: taskNotesQuery.queryKey });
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
  client: QueryClient = localQueryClient,
): Promise<BookmarkNoteSettings> {
  const saved = await clientApi<BookmarkNoteSettings>(
    client,
    bookmarkNotePath,
    { noteId },
    "PUT",
  );
  client.setQueryData(bookmarkNoteQuery.queryKey, saved);
  return saved;
}

export async function setDraftNote(
  noteId: string,
  client: QueryClient = localQueryClient,
): Promise<DraftNoteSettings> {
  const saved = await clientApi<DraftNoteSettings>(
    client,
    draftNotePath,
    { noteId },
    "PUT",
  );
  client.setQueryData(draftNoteQuery.queryKey, saved);
  return saved;
}

export async function resolveOrCreateDefaultDraftNote(
  defaultTitle: string,
  client: QueryClient = localQueryClient,
): Promise<{ noteId: string; created: boolean }> {
  const [setting, notes] = await Promise.all([
    client.fetchQuery({ ...draftNoteQuery, staleTime: 0 }),
    client.fetchQuery({ ...taskNotesQuery, staleTime: 0 }),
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
    return { noteId: target.id, created: false };
  }
  const created = await createTaskNote(
    {
      id: crypto.randomUUID(),
      title: defaultTitle.trim(),
      markdown: "",
    },
    client,
  );
  await setDraftNote(created.id, client);
  return { noteId: created.id, created: true };
}

export async function saveInputDraftToDefaultNote(
  input: {
    content: JSONContent;
    quote?: MessageQuote | null;
    assets?: readonly NoteDraftAsset[];
    origin?: NoteDraftOrigin;
    noteId?: string;
  },
  defaultTitle: string,
  client: QueryClient = localQueryClient,
): Promise<{ note: TaskNote; insertedBlocks: JSONContent[]; created: boolean }> {
  const insertedBlocks = buildNoteInputDraftBlocks(input);
  if (!insertedBlocks.length) {
    throw new Error("Draft content is empty");
  }
  const linkSessionId = input.origin?.conversation?.id;
  if (input.noteId) {
    const saved = await mutateTaskNoteMarkdown(
      input.noteId,
      (doc) => prependDraftEntryToDoc(doc, insertedBlocks),
      linkSessionId,
      client,
    );
    return { note: saved!, insertedBlocks, created: false };
  }
  const [setting, notes] = await Promise.all([
    client.fetchQuery({ ...draftNoteQuery, staleTime: 0 }),
    client.fetchQuery({ ...taskNotesQuery, staleTime: 0 }),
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
    const saved = await mutateTaskNoteMarkdown(
      target.id,
      (doc) => prependDraftEntryToDoc(doc, insertedBlocks),
      linkSessionId,
      client,
    );
    return { note: saved!, insertedBlocks, created: false };
  }
  const created = await createTaskNote(
    {
      id: crypto.randomUUID(),
      title: defaultTitle.trim(),
      markdown: noteDocToMarkdown({ type: "doc", content: insertedBlocks }),
    },
    client,
  );
  if (linkSessionId) {
    client.setQueryData<TaskNoteSummary[]>(
      taskNotesQuery.queryKey,
      (list) =>
        list?.map((item) =>
          item.id === created.id
            ? withSessionLink({ ...item, updatedAt: Date.now() }, linkSessionId)
            : item,
        ),
    );
  }
  await setDraftNote(created.id, client);
  void client.invalidateQueries({ queryKey: taskNotesQuery.queryKey });
  return { note: created, insertedBlocks, created: true };
}

export async function removeInputDraftFromNote(
  noteId: string,
  blocks: readonly JSONContent[],
  client: QueryClient = localQueryClient,
): Promise<boolean> {
  if (!noteId || !blocks.length) return false;
  let removed = false;
  await mutateTaskNoteMarkdown(
    noteId,
    (doc) => {
      const next = removeDraftEntryFromDoc(doc, blocks);
      if (!next.removed) return null;
      removed = true;
      return next.doc;
    },
    undefined,
    client,
  );
  return removed;
}

export async function restoreInputDraftToNote(
  noteId: string,
  blocks: readonly JSONContent[],
  linkSessionId?: string,
  client: QueryClient = localQueryClient,
): Promise<TaskNote | null> {
  if (!noteId || !blocks.length) return null;
  return mutateTaskNoteMarkdown(
    noteId,
    (doc) => prependDraftEntryToDoc(doc, blocks),
    linkSessionId,
    client,
  );
}

export async function appendConversationToNote(
  noteId: string,
  target: ConversationLinkAttrs,
  options: { remark?: string; asTask?: boolean } = {},
  client: QueryClient = localQueryClient,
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
    client,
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
  client: QueryClient = localQueryClient,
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
    client,
  );
  rememberRecentClipNote(saved!.id);
  return { note: saved!, insertedBlocks };
}

export async function createNoteWithClip(
  title: string,
  clip: NoteClipPayload,
  options: { remark?: string; asTask?: boolean } = {},
  client: QueryClient = localQueryClient,
): Promise<{ note: TaskNote; insertedBlocks: JSONContent[] }> {
  const taskId = options.asTask ? crypto.randomUUID() : undefined;
  const insertedBlocks = clipEntryBlocks(clip, {
    remark: options.remark,
    taskId,
  });
  const created = await createTaskNote(
    {
      id: crypto.randomUUID(),
      title: title.trim(),
      markdown: noteDocToMarkdown({ type: "doc", content: insertedBlocks }),
    },
    client,
  );
  client.setQueryData<TaskNoteSummary[]>(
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
  void client.invalidateQueries({ queryKey: taskNotesQuery.queryKey });
  rememberRecentClipNote(created.id);
  return { note: created, insertedBlocks };
}

export async function saveClipToDefaultNote(
  clip: NoteClipPayload,
  defaultTitle: string,
  client: QueryClient = localQueryClient,
): Promise<{ note: TaskNote; insertedBlocks: JSONContent[]; created: boolean }> {
  const [setting, notes] = await Promise.all([
    client.fetchQuery({ ...bookmarkNoteQuery, staleTime: 0 }),
    client.fetchQuery({ ...taskNotesQuery, staleTime: 0 }),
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
    const { note, insertedBlocks } = await saveClipToNote(
      target.id,
      clip,
      {
        position: "prepend",
      },
      client,
    );
    return { note, insertedBlocks, created: false };
  }
  const { note, insertedBlocks } = await createNoteWithClip(
    defaultTitle,
    clip,
    {},
    client,
  );
  await setBookmarkNote(note.id, client);
  return { note, insertedBlocks, created: true };
}

export async function moveClipBetweenNotes(
  fromNoteId: string,
  previousBlocks: readonly JSONContent[],
  destination: { kind: "note"; id: string } | { kind: "create"; title: string },
  clip: NoteClipPayload,
  options: { remark?: string; asTask?: boolean } = {},
  client: QueryClient = localQueryClient,
): Promise<{ note: TaskNote; insertedBlocks: JSONContent[]; removed: boolean }> {
  const result =
    destination.kind === "create"
      ? await createNoteWithClip(destination.title, clip, options, client)
      : await saveClipToNote(
          destination.id,
          clip,
          {
            ...options,
            position: "append",
          },
          client,
        );
  let removed = false;
  if (result.note.id !== fromNoteId && previousBlocks.length > 0) {
    const normalizedPreviousBlocks = markdownToNoteDoc(
      noteDocToMarkdown({ type: "doc", content: [...previousBlocks] }),
    ).content ?? [];
    try {
      const updated = await mutateTaskNoteMarkdown(
        fromNoteId,
        (doc) => {
          let next = removeBlocksFromDoc(doc, previousBlocks);
          if (!next.removed && normalizedPreviousBlocks.length > 0) {
            next = removeBlocksFromDoc(doc, normalizedPreviousBlocks);
          }
          if (!next.removed) return null;
          removed = true;
          return next.doc;
        },
        undefined,
        client,
      );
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
  client: QueryClient = localQueryClient,
): Promise<TaskNote> {
  const taskId = options.asTask ? crypto.randomUUID() : undefined;
  const created = await createTaskNote(
    {
      id: crypto.randomUUID(),
      title: title.trim(),
      markdown: noteDocToMarkdown({
        type: "doc",
        content: [
          conversationLinkParagraph(target, { remark: options.remark, taskId }),
        ],
      }),
    },
    client,
  );
  client.setQueryData<TaskNoteSummary[]>(
    taskNotesQuery.queryKey,
    (notes) =>
      notes?.map((item) =>
        item.id === created.id
          ? withSessionLink({ ...item, updatedAt: Date.now() }, target.id)
          : item,
      ),
  );
  void client.invalidateQueries({ queryKey: taskNotesQuery.queryKey });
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

export function taskNoteSnapshot(
  fallback: TaskNote,
  client: QueryClient = localQueryClient,
): NoteDraft {
  const saved =
    client.getQueryData<TaskNote>(taskNoteQuery(fallback.id).queryKey) ??
    fallback;
  return (
    clientStores.get(client)?.sessions.get(fallback.id)?.draft ?? {
      base: saved,
      note: saved,
    }
  );
}

export function saveTaskNote(
  id: string,
  client: QueryClient = localQueryClient,
): Promise<TaskNote> {
  return persistTaskNote(id, true, client);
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
    () => void persistTaskNote(id, false, session.client).catch(() => {}),
    delay,
  );
}

function persistTaskNote(
  id: string,
  flush: boolean,
  fallbackClient: QueryClient = localQueryClient,
): Promise<TaskNote> {
  const store = clientStores.get(fallbackClient);
  const session = store?.sessions.get(id);
  if (!session || !store) return fallbackClient.ensureQueryData(taskNoteQuery(id));
  const client = session.client;
  if (session.draft.error instanceof TaskNoteConflict)
    return Promise.reject(session.draft.error);
  clearTimeout(session.timer);
  if (session.pending)
    return flush
      ? session.pending.then(() => saveTaskNote(id, client))
      : session.pending;
  session.pending = (async () => {
    try {
      if (session.draft.error) {
        session.draft = { ...session.draft, error: undefined };
        publish(client, id);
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
          saved = await clientApi<TaskNote>(client, taskNotePath(id), input, "PUT");
        } catch (error) {
          if (error instanceof APIError && error.code === "task_note_version") {
            throw new TaskNoteConflict();
          }
          throw error;
        }
        if (store.sessions.get(id) !== session) {
          return saved;
        }
        const cached = await cacheTaskNote(saved, client);
        if (current.doc && !saved.merged) {
          parsedDocuments.set(cached, current.doc);
        }
        if (store.sessions.get(id) !== session) {
          return saved;
        }
        if (current === session.draft) {
          store.sessions.delete(id);
          publish(client, id);
          return saved;
        }
        // Advance the baseline while preserving newer edits made during the request.
        const titleEditedLocally =
          session.draft.note.title !== current.note.title;
        const projectEditedLocally =
          (session.draft.note.project ?? "") !== (current.note.project ?? "");
        const nextTitle = titleEditedLocally
          ? session.draft.note.title
          : saved.title;
        const nextProject = projectEditedLocally
          ? session.draft.note.project
          : saved.project;
        let nextDoc = session.draft.doc;
        let nextDirtyDoc = session.draft.dirtyDoc;
        let nextError = session.draft.error;

        if (saved.merged) {
          if (
            titleEditedLocally &&
            saved.title.trim() !== current.note.title.trim() &&
            session.draft.note.title.trim() !== saved.title.trim()
          ) {
            nextError = new TaskNoteConflict();
          }
          if (
            projectEditedLocally &&
            (saved.project ?? "").trim() !==
              (current.note.project ?? "").trim() &&
            (session.draft.note.project ?? "").trim() !==
              (saved.project ?? "").trim()
          ) {
            nextError = new TaskNoteConflict();
          }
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
          } else if (session.draft.doc) {
            const baseDoc =
              current.doc ??
              schema.nodeFromJSON(
                markdownToNoteDoc(current.base.markdown ?? ""),
              );
            const rebased = rebaseDisjointDoc(
              baseDoc,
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
        publish(client, id);
        if (session.draft.error instanceof TaskNoteConflict)
          throw session.draft.error;
        // An acknowledgement must not turn continuous typing into a write loop.
        // Autosave schedules newer edits normally; explicit flushes drain them.
        if (!flush) return saved;
      }
    } catch (error) {
      if (store.sessions.get(id) === session) {
        session.draft = { ...session.draft, error };
        session.dirtySince ??= Date.now();
        publish(client, id);
      }
      throw error;
    } finally {
      session.pending = undefined;
      if (store.sessions.get(id) === session) scheduleTaskNote(id, session);
    }
  })();
  return session.pending;
}

export function changeTaskNote(
  base: TaskNote,
  fields: Partial<Pick<TaskNote, "title" | "project">>,
  client: QueryClient = localQueryClient,
) {
  const draft = taskNoteSnapshot(base, client);
  const error =
    draft.error instanceof TaskNoteConflict ? draft.error : undefined;
  queueTaskDraft(
    { ...draft, error, note: { ...draft.note, ...fields } },
    client,
  );
}

function queueTaskDraft(
  draft: NoteDraft,
  client: QueryClient = localQueryClient,
) {
  const store = getClientStore(client);
  const { id } = draft.note;
  let session = store.sessions.get(id);
  const now = Date.now();
  if (!session) {
    session = { client, draft, changedAt: now };
    store.sessions.set(id, session);
  } else {
    session.client = client;
    session.draft = draft;
  }
  session.dirtySince ??= now;
  session.changedAt = now;
  scheduleTaskNote(id, session);
  publish(client, id);
}

export function changeTaskNoteDocument(
  note: TaskNote,
  before: ProseMirrorNode,
  after: ProseMirrorNode,
  client: QueryClient = localQueryClient,
) {
  const draft = taskNoteSnapshot(note, client);
  const current = noteDraftDocument(draft, before.type.schema);
  const doc = current.eq(before)
    ? after
    : rebaseDisjointDoc(before, after, current);
  if (doc?.eq(current)) return;
  const error =
    draft.error instanceof TaskNoteConflict ? draft.error : undefined;
  queueTaskDraft(
    doc
      ? { ...draft, error, doc, dirtyDoc: true }
      : { ...draft, doc: after, dirtyDoc: true, error: new TaskNoteConflict() },
    client,
  );
}

export function markTaskNoteComposing(
  id: string,
  before: ProseMirrorNode,
  client: QueryClient = localQueryClient,
) {
  const store = getClientStore(client);
  if (!store.compositions.has(id)) {
    store.compositions.set(id, before);
    syncDirtyClient(client, store);
  }
}

export function finishTaskNoteComposition(
  note: TaskNote,
  after?: ProseMirrorNode,
  client: QueryClient = localQueryClient,
) {
  const store = clientStores.get(client);
  if (!store) return;
  const before = store.compositions.get(note.id);
  store.compositions.delete(note.id);
  syncDirtyClient(client, store);
  if (before && after && !before.eq(after))
    changeTaskNoteDocument(note, before, after, client);
}

export async function recoverTaskNote(
  id: string,
  title: string,
  fallbackClient: QueryClient = localQueryClient,
) {
  const store = clientStores.get(fallbackClient);
  const session = store?.sessions.get(id);
  if (!session || !store || !(session.draft.error instanceof TaskNoteConflict))
    return;
  const client = session.client ?? fallbackClient;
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
  const latest = await clientApi<TaskNote>(client, taskNotePath(id));
  await cacheTaskNote(latest, client);
  const copy = await createTaskNote(input, client);
  if (current === store.sessions.get(id)?.draft) {
    store.sessions.delete(id);
    publish(client, id);
  }
  return copy;
}

export function flushDirtyClientNoteDrafts(client?: QueryClient): void {
  const targets = client ? [client] : [...dirtyClients];
  for (const target of targets) {
    const store = clientStores.get(target);
    if (!store) continue;
    for (const [id, session] of store.sessions) {
      if (
        store.compositions.has(id) ||
        session.draft.error instanceof TaskNoteConflict
      ) {
        continue;
      }
      void saveTaskNote(id, target).catch(() => {});
    }
  }
}

registerNoteDraftLifecycle({
  flushDirty: flushDirtyClientNoteDrafts,
  clearClient: clearClientNoteDrafts,
});

export function useUnsavedTaskWarning() {
  useEffect(() => {
    const flush = () => {
      flushDirtyClientNoteDrafts();
    };
    const hide = () => {
      if (document.visibilityState === "hidden") flush();
    };
    const warn = (event: BeforeUnloadEvent) => {
      if (dirtyClients.size === 0) return;
      flush();
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("blur", flush);
    window.addEventListener("online", flush);
    document.addEventListener("visibilitychange", hide);
    window.addEventListener("beforeunload", warn);
    return () => {
      window.removeEventListener("blur", flush);
      window.removeEventListener("online", flush);
      document.removeEventListener("visibilitychange", hide);
      window.removeEventListener("beforeunload", warn);
    };
  }, []);
}
