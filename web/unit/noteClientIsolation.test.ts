import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { registerHooks } from "node:module";
import { dirname, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath, pathToFileURL } from "node:url";
import {
  clientApiUrl,
  createQueryClient,
  registerClientPeer,
  type PeerNodeConfig,
} from "../src/api/client.ts";
import type { TaskNote } from "../src/api/types.gen.ts";

const webSrcDir = resolve(import.meta.dirname, "../src");

const stubI18nUrl = `${pathToFileURL(resolve(webSrcDir, "i18n/index.ts")).href}?unit-stub`;
const stubSonnerUrl = `${pathToFileURL(resolve(webSrcDir, "features/tasks/__sonner_stub__.ts")).href}?unit-stub`;
const stubTaskDocumentUrl = `${pathToFileURL(resolve(webSrcDir, "features/tasks/taskDocument.ts")).href}?unit-stub`;

let hooksInstalled = false;
function installTaskNoteNodeHooks() {
  if (hooksInstalled) return;
  hooksInstalled = true;
  registerHooks({
    resolve(specifier, context, nextResolve) {
      if (specifier === "@/i18n") {
        return { url: stubI18nUrl, shortCircuit: true };
      }
      if (specifier === "sonner") {
        return { url: stubSonnerUrl, shortCircuit: true };
      }
      if (
        (specifier === "./taskDocument" &&
          context.parentURL?.includes("/features/tasks/useTaskNote.ts")) ||
        specifier === "../src/features/tasks/taskDocument.ts"
      ) {
        return { url: stubTaskDocumentUrl, shortCircuit: true };
      }
      if (specifier.startsWith("@/")) {
        const base = resolve(webSrcDir, specifier.slice(2));
        for (const candidate of [base, `${base}.ts`, `${base}.tsx`, resolve(base, "index.ts")]) {
          if (existsSync(candidate)) {
            return { url: pathToFileURL(candidate).href, shortCircuit: true };
          }
        }
      }
      if (
        (specifier.startsWith("./") || specifier.startsWith("../")) &&
        context.parentURL?.startsWith("file://")
      ) {
        const parentUrlClean = context.parentURL.split("?")[0];
        const parentDir = dirname(fileURLToPath(parentUrlClean));
        const base = resolve(parentDir, specifier);
        if (!existsSync(base)) {
          for (const candidate of [`${base}.ts`, `${base}.tsx`]) {
            if (existsSync(candidate)) {
              return { url: pathToFileURL(candidate).href, shortCircuit: true };
            }
          }
        }
      }
      return nextResolve(specifier, context);
    },
    load(url, context, nextLoad) {
      if (url === stubI18nUrl) {
        return {
          format: "module",
          source: "export default { t: (k) => k };",
          shortCircuit: true,
        };
      }
      if (url === stubSonnerUrl) {
        return {
          format: "module",
          source: "export const toast = { error() {}, success() {} };",
          shortCircuit: true,
        };
      }
      if (url === stubTaskDocumentUrl) {
        const codecUrl = pathToFileURL(
          resolve(webSrcDir, "features/tasks/noteMarkdownCodec.ts"),
        ).href;
        return {
          format: "module",
          source: `
            import { Schema } from "@tiptap/pm/model";
            import { ReplaceStep } from "@tiptap/pm/transform";
            export { markdownToNoteDoc, noteDocToMarkdown } from ${JSON.stringify(codecUrl)};
            export const taskNoteSchema = new Schema({
              nodes: {
                doc: { content: "block+" },
                paragraph: {
                  group: "block",
                  content: "text*",
                  toDOM: () => ["p", 0],
                  parseDOM: [{ tag: "p" }],
                },
                text: { group: "inline" },
              },
            });
            export function taskBlocks() { return []; }
            export function taskDocumentChange(prev, next) {
              const start = prev.content.findDiffStart(next.content);
              if (start === null) return null;
              const end = prev.content.findDiffEnd(next.content);
              if (!end) return null;
              let endA = end.a;
              let endB = end.b;
              if (endA < start || endB < start) {
                const shift = Math.max(start - endA, start - endB);
                endA += shift;
                endB += shift;
              }
              return new ReplaceStep(start, endA, next.slice(start, endB));
            }
          `,
          shortCircuit: true,
        };
      }
      return nextLoad(url, context);
    },
  });
}

function makeNote(overrides: Partial<TaskNote> = {}): TaskNote {
  return {
    id: "shared-note-1",
    title: "Initial",
    project: "alpha",
    state: "active",
    markdown: "hello world",
    version: "v1",
    ...overrides,
  } as TaskNote;
}

test("distinct host QueryClients resolve isolated note-asset URLs without global state", () => {
  const localClient = createQueryClient();
  const hostAClient = createQueryClient();
  const hostBClient = createQueryClient();
  registerClientPeer(hostAClient, {
    nodeId: "host-alpha",
    spaceId: "",
  } as PeerNodeConfig);
  registerClientPeer(hostBClient, {
    nodeId: "host-beta",
    spaceId: "",
  } as PeerNodeConfig);

  const hash = "a".repeat(64);
  const path = `/tasks/note-assets/${hash}?name=pic.png`;
  assert.equal(clientApiUrl(localClient, path), `/api${path}`);
  assert.equal(
    clientApiUrl(hostAClient, path),
    `/api/nodes/host-alpha${path}`,
  );
  assert.equal(
    clientApiUrl(hostBClient, path),
    `/api/nodes/host-beta${path}`,
  );
});

test("note modules eliminate activeNoteClient singleton, isolate drafts per QueryClient, and wire lifecycle cleanup", () => {
  const tasksDir = resolve(import.meta.dirname, "../src/features/tasks");
  for (const file of [
    "noteAsset.ts",
    "noteMarkdown.ts",
    "useTaskNote.ts",
    "TasksPage.tsx",
    "WorkspaceNotes.tsx",
    "TaskNoteEditor.tsx",
    "TaskNoteView.tsx",
    "NoteBoardCanvas.tsx",
    "NoteWhiteboard.tsx",
    "NoteImageGallery.tsx",
    "TaskDispatchPanel.tsx",
    "NoteImport.tsx",
  ]) {
    const src = readFileSync(resolve(tasksDir, file), "utf8");
    assert.doesNotMatch(
      src,
      /\b(activeNoteClient|setActiveNoteClient|getActiveNoteClient)\b/,
      `${file} must not reference activeNoteClient singleton`,
    );
  }

  const useTaskNoteSrc = readFileSync(resolve(tasksDir, "useTaskNote.ts"), "utf8");
  assert.match(useTaskNoteSrc, /new WeakMap<QueryClient,\s*ClientDraftStore>/);
  assert.match(useTaskNoteSrc, /export function clearClientNoteDrafts\(/);

  const notePaneSrc = readFileSync(resolve(tasksDir, "TaskNotePane.tsx"), "utf8");
  assert.match(notePaneSrc, /key=\{\`\$\{host\.id\}:\$\{id\}\`\}/);

  const noteMarkdownSrc = readFileSync(resolve(tasksDir, "noteMarkdown.ts"), "utf8");
  assert.match(noteMarkdownSrc, /addNodeView\(\)/);
  assert.match(noteMarkdownSrc, /resolveRetainedApiBlobUrl/);

  const fileContextMenuSrc = readFileSync(
    resolve(import.meta.dirname, "../src/features/files/FileContextMenu.tsx"),
    "utf8",
  );
  assert.match(fileContextMenuSrc, /!host\.isRemote/);
});

test("runtime draft store isolates two QueryClients sharing the same note ID, clears cleanly, and refreshes base version via taskNoteSnapshot", async () => {
  installTaskNoteNodeHooks();
  const useTaskNote = await import("../src/features/tasks/useTaskNote.ts");
  const { taskNoteQuery } = await import("../src/features/tasks/noteQueries.ts");

  const hostAClient = createQueryClient();
  const hostBClient = createQueryClient();
  const noteA = makeNote({ id: "same-id", title: "Alpha Orig", version: "v1" });
  const noteB = makeNote({ id: "same-id", title: "Beta Orig", version: "v1" });

  try {
    // 1. Two hosts editing the exact same note ID keep completely isolated drafts.
    useTaskNote.changeTaskNote(noteA, { title: "Alpha Draft" }, hostAClient);
    useTaskNote.changeTaskNote(noteB, { title: "Beta Draft" }, hostBClient);

    assert.equal(
      useTaskNote.getTaskDraft(hostAClient, "same-id")?.note.title,
      "Alpha Draft",
    );
    assert.equal(
      useTaskNote.getTaskDraft(hostBClient, "same-id")?.note.title,
      "Beta Draft",
    );

    // 2. Clearing host A drafts cancels timers & wipes ONLY host A; host B remains intact.
    useTaskNote.clearClientNoteDrafts(hostAClient);
    assert.equal(useTaskNote.getTaskDraft(hostAClient, "same-id"), undefined);
    assert.equal(
      useTaskNote.getTaskDraft(hostBClient, "same-id")?.note.title,
      "Beta Draft",
    );

    // 3. After autosave updates QueryClient cache to v2, changeTaskNote with stale v1 base
    //    (e.g. Undo >500ms after moving a note) adopts cached v2 via taskNoteSnapshot.
    const savedV2 = makeNote({
      id: "same-id",
      title: "Alpha Moved",
      project: "beta",
      version: "v2",
    });
    hostAClient.setQueryData(taskNoteQuery("same-id").queryKey, savedV2);
    useTaskNote.changeTaskNote(noteA, { project: "alpha" }, hostAClient);

    const undoDraft = useTaskNote.getTaskDraft(hostAClient, "same-id");
    assert.ok(undoDraft);
    assert.equal(undoDraft.base.version, "v2");
    assert.equal(undoDraft.note.project, "alpha");
    assert.equal(undoDraft.note.title, "Alpha Moved");
  } finally {
    useTaskNote.clearClientNoteDrafts(hostAClient);
    useTaskNote.clearClientNoteDrafts(hostBClient);
  }
});

test("useTaskNote rebases body typed during title-save RTT on merged response, flags concurrent title conflicts, and recovers after transient errors", async () => {
  installTaskNoteNodeHooks();
  const useTaskNote = await import("../src/features/tasks/useTaskNote.ts");
  const { markdownToNoteDoc, taskNoteSchema } = await import(
    "../src/features/tasks/taskDocument.ts"
  );
  const {
    decodeSelectedTaskNote,
    encodeSelectedTaskNote,
    readSelectedTaskNoteId,
  } = await import("../src/features/tasks/noteQueries.ts");

  // 1. Shared lever:task-note key helpers parse both scoped and legacy bare note IDs cleanly.
  assert.equal(encodeSelectedTaskNote("node-1", "note-9"), "node-1::note-9");
  assert.deepEqual(decodeSelectedTaskNote("node-1::note-9", "local"), {
    hostId: "node-1",
    noteId: "note-9",
  });
  assert.deepEqual(decodeSelectedTaskNote("legacy-note", "local"), {
    hostId: "local",
    noteId: "legacy-note",
  });
  assert.equal(readSelectedTaskNoteId("node-1", "node-1::note-9"), "note-9");
  assert.equal(readSelectedTaskNoteId("local", "node-1::note-9"), "");
  assert.equal(readSelectedTaskNoteId("local", "legacy-note"), "legacy-note");

  const originalFetch = globalThis.fetch;
  const client = createQueryClient();
  const initialNote = makeNote({
    id: "note-merge",
    title: "Title v1",
    project: "proj-a",
    markdown: "Alpha line\n\nOmega line",
    version: "v1",
  });

  try {
    // 2. Title save starts with current.doc === undefined; user edits body during RTT;
    //    server returns merged === true with remote edits to another paragraph -> must rebase, not drop!
    let resolvePut!: (res: Response) => void;
    let putCount = 0;
    const putPayloads: Array<Record<string, unknown>> = [];
    globalThis.fetch = (async (_url: string | URL | Request, init?: RequestInit) => {
      putCount += 1;
      if (typeof init?.body === "string") {
        putPayloads.push(JSON.parse(init.body) as Record<string, unknown>);
      }
      if (putCount === 1) {
        return new Promise<Response>((resolve) => {
          resolvePut = resolve;
        });
      }
      const body = putPayloads[putPayloads.length - 1];
      return new Response(
        JSON.stringify({ ...initialNote, ...body, version: `v${putCount + 1}`, merged: false }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as typeof fetch;

    useTaskNote.changeTaskNote(initialNote, { title: "Title v2" }, client);
    const savePromise = useTaskNote.saveTaskNote(initialNote.id, client);

    // While title PUT is in flight (current.doc === undefined), user edits paragraph 1.
    const beforeDoc = taskNoteSchema.nodeFromJSON(
      markdownToNoteDoc(initialNote.markdown),
    );
    const afterDoc = taskNoteSchema.nodeFromJSON(
      markdownToNoteDoc("Alpha local edit\n\nOmega line"),
    );
    useTaskNote.changeTaskNoteDocument(initialNote, beforeDoc, afterDoc, client);

    // Server resolves title save with merged === true containing remote edit to paragraph 2.
    resolvePut(
      new Response(
        JSON.stringify({
          ...initialNote,
          title: "Title v2",
          markdown: "Alpha line\n\nOmega remote edit",
          version: "v2",
          merged: true,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    await savePromise;

    // Second save must preserve BOTH local edit AND remote merged edit.
    assert.equal(putPayloads.length, 2);
    assert.match(String(putPayloads[1].markdown), /Alpha local edit/);
    assert.match(String(putPayloads[1].markdown), /Omega remote edit/);

    // 3. Concurrent title edit during RTT when server merged a different remote title raises TaskNoteConflict.
    const titleNote = makeNote({
      id: "note-title-conflict",
      title: "Orig",
      markdown: "Body",
      version: "v1",
    });
    let resolveTitlePut!: (res: Response) => void;
    globalThis.fetch = (async () =>
      new Promise<Response>((resolve) => {
        resolveTitlePut = resolve;
      })) as typeof fetch;

    useTaskNote.changeTaskNote(titleNote, { project: "p2" }, client);
    const titleSave = useTaskNote.saveTaskNote(titleNote.id, client);
    useTaskNote.changeTaskNote(titleNote, { title: "Local Title" }, client);
    resolveTitlePut(
      new Response(
        JSON.stringify({
          ...titleNote,
          title: "Remote Title",
          project: "p2",
          version: "v2",
          merged: true,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    await assert.rejects(titleSave, (err: unknown) => err instanceof useTaskNote.TaskNoteConflict);

    // 4. Transient network error is cleared on further typing and retried via flushDirtyClientNoteDrafts.
    const retryNote = makeNote({
      id: "note-transient-retry",
      title: "Start",
      markdown: "Text",
      version: "v1",
    });
    let shouldFail = true;
    let attempts = 0;
    globalThis.fetch = (async (_url: string | URL | Request, init?: RequestInit) => {
      attempts += 1;
      if (shouldFail) {
        return new Response(JSON.stringify({ error: "offline" }), { status: 503 });
      }
      const parsed = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
      return new Response(
        JSON.stringify({ ...retryNote, ...parsed, version: "v2", merged: false }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as typeof fetch;

    useTaskNote.changeTaskNote(retryNote, { title: "Edited 1" }, client);
    await assert.rejects(() => useTaskNote.saveTaskNote(retryNote.id, client));
    assert.ok(useTaskNote.getTaskDraft(client, retryNote.id)?.error);

    // Further typing clears non-conflict transient error.
    useTaskNote.changeTaskNote(retryNote, { title: "Edited 2" }, client);
    assert.equal(useTaskNote.getTaskDraft(client, retryNote.id)?.error, undefined);

    // Reconnect flush persists cleanly once network recovers.
    shouldFail = false;
    useTaskNote.flushDirtyClientNoteDrafts(client);
    await new Promise((resolve) => setTimeout(resolve, 20));
    assert.equal(useTaskNote.getTaskDraft(client, retryNote.id), undefined);
    assert.ok(attempts >= 2);
  } finally {
    globalThis.fetch = originalFetch;
    useTaskNote.clearClientNoteDrafts(client);
    client.clear();
  }
});
