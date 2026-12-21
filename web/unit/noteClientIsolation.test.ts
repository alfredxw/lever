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
        specifier === "./taskDocument" &&
        context.parentURL?.includes("/features/tasks/useTaskNote.ts")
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
            export function taskDocumentChange() { return null; }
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
