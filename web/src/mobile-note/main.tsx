// The mobile apps edit notes with the desktop editor schema in a lightweight local web view.
// The app owns saving, sync, sheets and the floating toolbar; this page renders
// the scrollable header (title + project) and the TipTap document over plain Markdown.
import "@/i18n";
import i18n from "i18next";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import ReactDOM from "react-dom/client";
import { useTranslation } from "react-i18next";
import {
  Fragment,
  Slice,
  type Node as ProseMirrorNode,
} from "@tiptap/pm/model";
import type { EditorProps } from "@tiptap/pm/view";
import { EditorContent, useEditor, type Editor } from "@tiptap/react";
import { active } from "@/api/client";
import type {
  Agent,
  Avatar,
  NoteHandover,
  TaskExecution,
} from "@/api/types.gen";
import type { TaskWorkflow } from "@/features/tasks/taskWorkflow";
import { textPrompt } from "@/features/chat/prompt";
import { NoteAgentsContext } from "@/features/tasks/AgentMentionView";
import { uploadNoteAsset, type NoteAsset } from "@/features/tasks/noteAsset";
import {
  agentMentionContent,
  noteTaskIndex,
  setTaskMarker,
  taskBlocks,
  taskDispatchAgent,
  taskDocumentChange,
  taskImages,
  taskStatus,
  toggleTaskDone,
} from "@/features/tasks/noteDocumentCore";
import {
  markdownToNoteDoc,
  noteDocToMarkdown,
} from "@/features/tasks/noteMarkdownCodec";
import {
  appendTaskBlocks,
  imageSlice,
  taskAtImagePosition,
} from "@/features/tasks/noteImageEditing";
import {
  emptyTaskAttrs,
  hasTaskCheckbox,
  isolateNoteEdit,
  noteBlockType,
  type NoteBlockType,
} from "@/features/tasks/taskEditing";
import {
  useTaskControls,
  type TaskLine,
} from "@/features/tasks/useTaskControls";
import {
  classifySaveAck,
  coalescePendingRemoteUpdate,
  mergeMobileNoteProject,
  mergeMobileNoteTitle,
  normalizeMobileNoteProject,
  normalizeMobileNoteTitle,
  reconcileRemoteMetaField,
  type PendingRemoteUpdate,
} from "./syncState";
import {
  mobileParseTaskMarkdown,
  mobileTaskNoteExtensions,
  mobileTaskPrompt,
} from "./mobileNoteExtensions";
import "@/index.css";
import "@/features/tasks/tasks.css";
import "./mobile-note.css";

function resolveMobileLocale(raw?: string): string {
  const candidate = (
    raw ||
    (typeof navigator !== "undefined" ? navigator.language : "") ||
    "en-US"
  ).toLowerCase();
  return candidate.startsWith("zh") ? "zh-CN" : "en-US";
}

function applyLocale(raw?: string) {
  const target = resolveMobileLocale(raw);
  if (i18n.language !== target) {
    void i18n.changeLanguage(target);
  }
}

applyLocale();

// Custom WKURLSchemeHandler (`lever-note://`) runs in a non-secure context where
// WebKit omits `crypto.randomUUID` and `navigator.clipboard`.
if (
  typeof crypto !== "undefined" &&
  typeof crypto.randomUUID !== "function"
) {
  crypto.randomUUID = () => {
    const bytes = new Uint8Array(16);
    crypto.getRandomValues(bytes);
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join(
      "",
    );
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
  };
}

const hasNativeBridge = () =>
  Boolean(window.webkit?.messageHandlers.leverNote || window.leverNoteAndroid);

const post = (message: unknown) => {
  if (window.webkit?.messageHandlers.leverNote) {
    window.webkit.messageHandlers.leverNote.postMessage(message);
  } else if (window.leverNoteAndroid) {
    window.leverNoteAndroid.postMessage(JSON.stringify(message));
  }
};

if (typeof navigator !== "undefined" && !navigator.clipboard) {
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: {
      writeText: async (text: string) => {
        post({ type: "copy", text });
      },
    },
  });
}

function arrayBufferToBase64(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  const chunkSize = 0x8000;
  const parts: string[] = [];
  for (let i = 0; i < bytes.length; i += chunkSize) {
    parts.push(
      String.fromCharCode(
        ...bytes.subarray(i, Math.min(i + chunkSize, bytes.length)),
      ),
    );
  }
  return btoa(parts.join(""));
}

function extractAssetHash(value: string | null | undefined): string | undefined {
  if (!value) return undefined;
  const direct = /^\.assets\/([a-f0-9]{64})$/.exec(value)?.[1];
  if (direct) return direct;
  const route = /\/api\/tasks\/note-assets\/([a-f0-9]{64})(?:$|\?)/.exec(
    value,
  )?.[1];
  return route;
}

const pendingAssetUploads = new Map<
  string,
  { resolve: (asset: NoteAsset) => void; reject: (err: Error) => void }
>();

// Bridge FormData note-asset uploads (clipboard image paste) to native
// WorksStore.storeAsset so they work offline and sync cleanly.
if (typeof window !== "undefined" && typeof window.fetch === "function") {
  const nativeFetch = window.fetch.bind(window);
  window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const method = (
      init?.method ??
      (input instanceof Request ? input.method : "GET")
    ).toUpperCase();
    if (method === "POST" && init?.body instanceof FormData) {
      const rawURL =
        typeof input === "string"
          ? input
          : input instanceof URL
            ? input.href
            : input.url;
      let pathname = "";
      try {
        pathname = new URL(rawURL, window.location.href).pathname;
      } catch {
        pathname = "";
      }
      if (/^\/api\/tasks\/(?:notes\/[^/]+\/assets|note-assets)$/.test(pathname)) {
        const entry = init.body.get("file");
        if (entry instanceof Blob && hasNativeBridge()) {
          const name =
            entry instanceof File && entry.name ? entry.name : "asset";
          const data = arrayBufferToBase64(await entry.arrayBuffer());
          const requestId = crypto.randomUUID();
          const asset = await new Promise<NoteAsset>((resolve, reject) => {
            pendingAssetUploads.set(requestId, { resolve, reject });
            post({
              type: "storeAsset",
              requestId,
              name,
              mimeType: entry.type || "",
              data,
            });
          });
          return new Response(JSON.stringify(asset), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          });
        }
      }
    }
    return nativeFetch(input, init);
  };
}

type MobileAgent = Pick<Agent, "id" | "name"> & {
  avatar?: Avatar;
  archived?: boolean;
};

type Load = {
  id: string;
  version?: string;
  title?: string;
  project?: string;
  markdown: string;
  baseMarkdown?: string;
  baseTitle?: string;
  baseProject?: string;
  agents: MobileAgent[];
  executions?: TaskExecution[];
  workflows?: TaskWorkflow[];
  handover?: NoteHandover;
  editable: boolean;
  dark: boolean;
  locale?: string;
  force?: boolean;
  loadSeq?: number;
};

type RemoteUpdate = PendingRemoteUpdate;

type SaveAck = {
  seq?: number;
  version: string;
  clientEditGen?: number;
  clientSessionId?: string;
  merged?: boolean;
  savedMarkdown?: string;
  title?: string;
  project?: string;
  sentMarkdown?: string;
  sentTitle?: string;
  sentProject?: string;
};

type SyncMeta = {
  title?: string;
  project?: string;
  editable?: boolean;
  dark?: boolean;
  locale?: string;
  agents?: MobileAgent[];
  executions?: TaskExecution[];
  workflows?: TaskWorkflow[];
  handover?: NoteHandover;
};

type Command =
  | { name: "mark"; mark: "bold" | "italic" | "strike" | "code" }
  | { name: "block"; block: NoteBlockType }
  | { name: "undo" | "redo" | "blur" }
  | { name: "agent"; agent: Pick<Agent, "id" | "name"> }
  | { name: "asset"; asset: NoteAsset };

type FocusTarget = "none" | "meta" | "editor";

declare global {
  interface Window {
    leverNote: {
      load(note: Load): void;
      applyRemote(update: RemoteUpdate): void;
      ackSave(ack: SaveAck): void;
      sync(meta: SyncMeta): void;
      replace(markdown: string): void;
      command(command: Command): void;
      flush(): void;
      clear(): void;
      setDark(dark: boolean): void;
      setBottomInset(px: number): void;
      resolveAsset(requestId: string, asset?: NoteAsset, error?: string): void;
    };
    webkit?: {
      messageHandlers: { leverNote: { postMessage(message: unknown): void } };
    };
    leverNoteAndroid?: {
      postMessage(payload: string): void;
    };
  }
}

function toggleTaskCheckboxesOff(editor: Editor): boolean {
  const { state, view } = editor;
  const { from, to } = state.selection;
  const targets: { pos: number; attrs: Record<string, unknown> }[] = [];
  let allTasks = true;
  state.doc.nodesBetween(from, to, (node, pos) => {
    if (!node.isTextblock) return;
    if (from !== to && to === pos + 1) return false;
    if (node.type.name !== "paragraph" || !hasTaskCheckbox(node)) {
      allTasks = false;
      return false;
    }
    targets.push({ pos, attrs: node.attrs });
    return false;
  });
  if (!allTasks || targets.length === 0) return false;
  const tr = state.tr;
  for (const item of targets) {
    tr.setNodeMarkup(item.pos, undefined, {
      ...item.attrs,
      ...emptyTaskAttrs,
    });
  }
  isolateNoteEdit(tr);
  view.dispatch(tr);
  return true;
}

function safeNodeFromMarkdown(
  editor: Editor,
  markdown: string | undefined,
): ProseMirrorNode | null {
  if (markdown === undefined) return null;
  try {
    return editor.schema.nodeFromJSON(markdownToNoteDoc(markdown));
  } catch {
    return null;
  }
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

function applyMinimalStep(editor: Editor, target: ProseMirrorNode): boolean {
  const step = taskDocumentChange(editor.state.doc, target);
  if (!step) return false;
  const tr = editor.state.tr
    .step(step)
    .setMeta("addToHistory", false)
    .setMeta("remoteSync", true);
  editor.view.dispatch(tr);
  return true;
}

function NoteEditor({
  note,
  onMetaEdited,
  syncMetaRef,
}: {
  note: Load;
  onMetaEdited: (title: string, project: string) => void;
  syncMetaRef: React.MutableRefObject<((meta: SyncMeta) => void) | null>;
}) {
  const { t } = useTranslation();
  const [title, setTitle] = useState(note.title ?? "");
  const [project, setProject] = useState(note.project ?? "");
  const [selectionState, setSelectionState] = useState<{
    revision?: object;
    pos: number | undefined;
  }>({ pos: undefined });

  const titleRef = useRef<HTMLTextAreaElement>(null);
  const projectRef = useRef<HTMLInputElement>(null);
  const headerAnchorRef = useRef<HTMLDivElement>(null);
  const titleComposing = useRef(false);
  const projectComposing = useRef(false);
  const editorComposing = useRef(false);
  const compEndTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined,
  );
  const changeTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined,
  );
  const metaTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined,
  );
  const dirtyContent = useRef(false);
  const dirtyMeta = useRef(false);
  const editGenRef = useRef(0);
  const sessionIdRef = useRef(crypto.randomUUID());
  const lastAckSeqRef = useRef(0);
  const lastSyncedDocRef = useRef<ProseMirrorNode | null>(null);
  const lastSyncedTitleRef = useRef<string>(note.baseTitle ?? note.title ?? "");
  const lastSyncedProjectRef = useRef<string>(
    note.baseProject ?? note.project ?? "",
  );
  const pendingRemoteTitleRef = useRef<string | undefined>(undefined);
  const pendingRemoteProjectRef = useRef<string | undefined>(undefined);
  const pendingRemoteRef = useRef<RemoteUpdate | null>(null);
  const lastStateSig = useRef("");
  const lastFocusTarget = useRef<FocusTarget>("none");
  const focusTimer = useRef<ReturnType<typeof setTimeout> | undefined>(
    undefined,
  );
  const appliedLoadSeq = useRef<number>(note.loadSeq ?? 0);
  const editorRef = useRef<Editor | null>(null);
  const editableRef = useRef(note.editable);
  editableRef.current = note.editable;
  const titleStateRef = useRef(title);
  titleStateRef.current = title;
  const projectStateRef = useRef(project);
  projectStateRef.current = project;

  useEffect(() => {
    document.body.dataset.noteEditable = String(note.editable);
  }, [note.editable]);

  const applyExternalMetaFields = useCallback(
    (fields: {
      title?: string;
      project?: string;
      baseTitle?: string;
      baseProject?: string;
      notifyParent?: boolean;
    }) => {
      let nextTitle = titleStateRef.current;
      let nextProject = projectStateRef.current;
      let changed = false;

      if (fields.title !== undefined) {
        const res = reconcileRemoteMetaField({
          incoming: fields.title,
          currentValue: titleStateRef.current,
          lastSynced: lastSyncedTitleRef.current,
          baseValue: fields.baseTitle,
          dirtyMeta: dirtyMeta.current,
          composing: titleComposing.current,
          normalize: normalizeMobileNoteTitle,
        });
        lastSyncedTitleRef.current = res.lastSynced;
        pendingRemoteTitleRef.current = res.deferred;
        if (res.changedDom) {
          nextTitle = res.value;
          titleStateRef.current = res.value;
          setTitle(res.value);
          changed = true;
        }
      }

      if (fields.project !== undefined) {
        const res = reconcileRemoteMetaField({
          incoming: fields.project,
          currentValue: projectStateRef.current,
          lastSynced: lastSyncedProjectRef.current,
          baseValue: fields.baseProject,
          dirtyMeta: dirtyMeta.current,
          composing: projectComposing.current,
          normalize: normalizeMobileNoteProject,
        });
        lastSyncedProjectRef.current = res.lastSynced;
        pendingRemoteProjectRef.current = res.deferred;
        if (res.changedDom) {
          nextProject = res.value;
          projectStateRef.current = res.value;
          setProject(res.value);
          changed = true;
        }
      }

      if (changed && fields.notifyParent !== false) {
        onMetaEdited(nextTitle, nextProject);
      }
    },
    [onMetaEdited],
  );

  useEffect(() => {
    syncMetaRef.current = (meta: SyncMeta) => {
      applyExternalMetaFields({
        title: meta.title,
        project: meta.project,
        notifyParent: false,
      });
    };
    return () => {
      syncMetaRef.current = null;
    };
  }, [syncMetaRef, applyExternalMetaFields]);

  const resizeTitle = useCallback(() => {
    const el = titleRef.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.max(34, el.scrollHeight)}px`;
  }, []);

  useLayoutEffect(() => {
    resizeTitle();
  }, [title, resizeTitle]);

  useEffect(() => {
    window.addEventListener("resize", resizeTitle);
    return () => window.removeEventListener("resize", resizeTitle);
  }, [resizeTitle]);

  // Tell native navigation header whether the inline document title has scrolled out of view.
  useEffect(() => {
    const target = headerAnchorRef.current;
    if (!target) return;
    let lastScrolled: boolean | undefined;
    const observer = new IntersectionObserver(
      ([entry]) => {
        const scrolled = !entry.isIntersecting;
        if (scrolled !== lastScrolled) {
          lastScrolled = scrolled;
          post({ type: "titleScrolled", scrolled });
        }
      },
      { rootMargin: "-52px 0px 0px 0px", threshold: 0 },
    );
    observer.observe(target);
    return () => observer.disconnect();
  }, []);

  const reportFocus = useCallback((next: FocusTarget) => {
    clearTimeout(focusTimer.current);
    if (next === "none") {
      focusTimer.current = setTimeout(() => {
        const activeEl = document.activeElement;
        let resolved: FocusTarget = "none";
        if (activeEl?.closest(".ProseMirror")) {
          resolved = "editor";
        } else if (activeEl?.closest(".mobile-note-doc-header")) {
          resolved = "meta";
        }
        if (lastFocusTarget.current !== resolved) {
          lastFocusTarget.current = resolved;
          post({ type: "focus", target: resolved });
        }
      }, 60);
      return;
    }
    if (lastFocusTarget.current !== next) {
      lastFocusTarget.current = next;
      post({ type: "focus", target: next });
    }
  }, []);

  const extensions = useMemo(
    () => mobileTaskNoteExtensions(note.id),
    [note.id],
  );
  const agentList = useMemo(
    () =>
      note.agents.map(
        (agent) =>
          ({
            ...agent,
            archived: agent.archived ?? false,
          }) as Agent,
      ),
    [note.agents],
  );
  const agentsMap = useMemo(
    () => new Map(agentList.map((agent) => [agent.id, agent])),
    [agentList],
  );
  const availableAgents = useMemo(
    () => agentList.filter((a) => !a.archived),
    [agentList],
  );
  const executionsMap = useMemo(
    () => new Map((note.executions ?? []).map((ex) => [ex.taskId, ex])),
    [note.executions],
  );
  const workflowsMap = useMemo(
    () => new Map((note.workflows ?? []).map((wf) => [wf.taskId, wf])),
    [note.workflows],
  );

  const emitState = useCallback((ed: Editor) => {
    const marks = (["bold", "italic", "strike", "code"] as const).filter(
      (mark) => ed.isActive(mark),
    );
    const block = String(noteBlockType(ed.state.selection.$from));
    const canUndo = ed.can().undo();
    const canRedo = ed.can().redo();
    const sig = `${marks.join(",")}|${block}|${canUndo}|${canRedo}`;
    if (sig !== lastStateSig.current) {
      lastStateSig.current = sig;
      post({ type: "state", marks, block, canUndo, canRedo });
    }
    const { $from } = ed.state.selection;
    const rev = noteTaskIndex.getState(ed.state)?.revision;
    const pos =
      $from.parent.type.name === "paragraph" &&
      (!$from.parent.content.size || hasTaskCheckbox($from.parent))
        ? $from.before()
        : undefined;
    setSelectionState((cur) =>
      cur.revision === rev && cur.pos === pos ? cur : { revision: rev, pos },
    );
  }, []);

  const flushMeta = useCallback((immediate = false) => {
    clearTimeout(metaTimer.current);
    metaTimer.current = undefined;
    if (!dirtyMeta.current) return;
    dirtyMeta.current = false;
    const gen = ++editGenRef.current;
    post({
      type: "metaChange",
      title: titleStateRef.current,
      project: projectStateRef.current,
      editGen: gen,
      sessionId: sessionIdRef.current,
      immediate,
    });
  }, []);

  const scheduleMetaPost = useCallback(
    (nextTitle: string, nextProject: string) => {
      titleStateRef.current = nextTitle;
      projectStateRef.current = nextProject;
      onMetaEdited(nextTitle, nextProject);
      dirtyMeta.current = true;
      clearTimeout(metaTimer.current);
      metaTimer.current = setTimeout(() => {
        flushMeta(false);
      }, 250);
    },
    [flushMeta, onMetaEdited],
  );

  const flushEditorContent = useCallback(
    (ed: Editor | null, immediate = false) => {
      clearTimeout(changeTimer.current);
      changeTimer.current = undefined;
      if (!ed || ed.isDestroyed || !dirtyContent.current) return;
      dirtyContent.current = false;
      const gen = ++editGenRef.current;
      post({
        type: "change",
        markdown: noteDocToMarkdown(ed.getJSON()),
        editGen: gen,
        sessionId: sessionIdRef.current,
        immediate,
      });
    },
    [],
  );

  const scheduleContentPost = useCallback(
    (ed: Editor) => {
      dirtyContent.current = true;
      if (editorComposing.current || ed.view.composing) return;
      clearTimeout(changeTimer.current);
      changeTimer.current = setTimeout(() => {
        flushEditorContent(ed, false);
      }, 160);
    },
    [flushEditorContent],
  );

  const applyRemoteUpdate = useCallback(
    (ed: Editor, update: RemoteUpdate) => {
      if (ed.isDestroyed) return;
      if (editorComposing.current || ed.view.composing) {
        pendingRemoteRef.current = coalescePendingRemoteUpdate(
          pendingRemoteRef.current,
          update,
        );
        return;
      }
      pendingRemoteRef.current = null;

      const incomingDoc = safeNodeFromMarkdown(ed, update.markdown);
      if (!incomingDoc) return;

      const baseDoc =
        safeNodeFromMarkdown(ed, update.baseMarkdown) ?? lastSyncedDocRef.current;
      const baseTitle = update.baseTitle ?? lastSyncedTitleRef.current;
      const baseProject = update.baseProject ?? lastSyncedProjectRef.current;

      const incomingTitle = update.title ?? lastSyncedTitleRef.current;
      const incomingProject = update.project ?? lastSyncedProjectRef.current;

      const hasLocalDocChanges =
        dirtyContent.current ||
        (baseDoc !== null && !ed.state.doc.eq(baseDoc));
      const hasLocalMetaChanges =
        dirtyMeta.current ||
        normalizeMobileNoteTitle(titleStateRef.current) !==
          normalizeMobileNoteTitle(baseTitle) ||
        normalizeMobileNoteProject(projectStateRef.current) !==
          normalizeMobileNoteProject(baseProject);

      // Fast path: incoming doc matches current editor state verbatim and
      // there are no divergent local metadata edits to merge.
      if (ed.state.doc.eq(incomingDoc) && !hasLocalMetaChanges) {
        lastSyncedDocRef.current = incomingDoc;
        applyExternalMetaFields({
          title: update.title,
          project: update.project,
          baseTitle,
          baseProject,
        });
        return;
      }

      // Clean remote update with no local uncommitted changes -> minimal ReplaceStep.
      if (!hasLocalDocChanges && !hasLocalMetaChanges) {
        applyMinimalStep(ed, incomingDoc);
        lastSyncedDocRef.current = incomingDoc;
        applyExternalMetaFields({
          title: update.title,
          project: update.project,
          baseTitle,
          baseProject,
        });
        emitState(ed);
        return;
      }

      // Local uncommitted edits exist -> attempt disjoint ReplaceStep rebase;
      // overlapping edits defer to Host line-level diff3 or conflict recovery.
      const mergedDoc = ed.state.doc.eq(incomingDoc)
        ? ed.state.doc
        : baseDoc
          ? rebaseDisjointDoc(baseDoc, ed.state.doc, incomingDoc)
          : null;
      const mergedTitle = mergeMobileNoteTitle(
        baseTitle,
        titleStateRef.current,
        incomingTitle,
      );
      const mergedProject = mergeMobileNoteProject(
        baseProject,
        projectStateRef.current,
        incomingProject,
      );

      if (!mergedDoc || mergedTitle === null || mergedProject === null) {
        // True overlapping conflict — keep local edits intact and notify native layer.
        post({ type: "remoteConflict", version: update.version ?? "" });
        return;
      }

      if (!ed.state.doc.eq(mergedDoc)) {
        applyMinimalStep(ed, mergedDoc);
      }
      lastSyncedDocRef.current = incomingDoc;
      lastSyncedTitleRef.current = incomingTitle;
      lastSyncedProjectRef.current = incomingProject;
      pendingRemoteTitleRef.current = undefined;
      pendingRemoteProjectRef.current = undefined;
      if (mergedTitle !== titleStateRef.current) {
        titleStateRef.current = mergedTitle;
        setTitle(mergedTitle);
      }
      if (mergedProject !== projectStateRef.current) {
        projectStateRef.current = mergedProject;
        setProject(mergedProject);
      }
      onMetaEdited(mergedTitle, mergedProject);
      dirtyContent.current = false;
      dirtyMeta.current = false;
      clearTimeout(changeTimer.current);
      clearTimeout(metaTimer.current);
      const gen = ++editGenRef.current;
      post({
        type: "rebased",
        version: update.version ?? "",
        title: mergedTitle,
        project: mergedProject,
        markdown: noteDocToMarkdown(mergedDoc.toJSON()),
        editGen: gen,
        sessionId: sessionIdRef.current,
      });
      emitState(ed);
    },
    [applyExternalMetaFields, emitState, onMetaEdited],
  );

  const insertPastedFiles = useCallback(
    async (ed: Editor, files: File[], at: number) => {
      const task = taskAtImagePosition(ed.state.doc.resolve(at));
      let position = at;
      const mapPosition = ({
        transaction,
      }: {
        transaction: { mapping: { map(pos: number): number } };
      }) => {
        position = transaction.mapping.map(position);
      };
      ed.on("transaction", mapPosition);
      try {
        const nodes: ProseMirrorNode[] = [];
        for (const file of files) {
          const asset = await uploadNoteAsset(note.id, file);
          if (ed.isDestroyed) return;
          nodes.push(ed.schema.nodes.noteAsset.create(asset));
        }
        if (!nodes.length || ed.isDestroyed) return;
        const tr = ed.state.tr;
        if (!task || !appendTaskBlocks(tr, task, nodes)) {
          tr.insert(
            Math.min(position, ed.state.doc.content.size),
            Fragment.fromArray(nodes),
          );
        }
        isolateNoteEdit(tr);
        ed.view.dispatch(tr.scrollIntoView());
        dirtyContent.current = true;
        flushEditorContent(ed, true);
        emitState(ed);
      } catch {
        // Native side reports banner on asset store failure.
      } finally {
        ed.off("transaction", mapPosition);
      }
    },
    [note.id, flushEditorContent, emitState],
  );

  const insertPastedFilesRef = useRef(insertPastedFiles);
  insertPastedFilesRef.current = insertPastedFiles;

  const editorProps = useMemo<EditorProps>(
    () => ({
      attributes: {
        role: "textbox",
        "aria-multiline": "true",
        "aria-label": t("tasks.note"),
        "data-placeholder": t("tasks.placeholder"),
        class: "task-note-prose",
      },
      clipboardTextParser: (text, $context, plain, view) => {
        const literal =
          plain || $context.marks().some((mark) => mark.type.spec.code);
        const content = Fragment.fromJSON(
          view.state.schema,
          (literal ? textPrompt(text) : mobileParseTaskMarkdown(text)).content,
        );
        return Slice.maxOpen(content);
      },
      handlePaste: (view, event, slice) => {
        const data = event.clipboardData;
        const files = Array.from(data?.files ?? []);
        const ed = editorRef.current;
        if (files.length && ed && editableRef.current && !view.composing) {
          void insertPastedFilesRef.current(
            ed,
            files,
            view.state.selection.to,
          );
          return true;
        }
        if (
          !slice.size ||
          view.state.selection.$from.parent.type.spec.code ||
          data?.types.includes("vscode-editor-data")
        ) {
          return false;
        }
        const tr = view.state.tr;
        const images = imageSlice(slice);
        const task = images && taskAtImagePosition(view.state.selection.$from);
        if (!images || !task || !appendTaskBlocks(tr, task, images)) {
          tr.replaceSelection(slice);
        }
        tr.scrollIntoView().setMeta("paste", true);
        isolateNoteEdit(tr);
        view.dispatch(tr);
        return true;
      },
    }),
    [t],
  );

  const [initialContent] = useState(() => markdownToNoteDoc(note.markdown ?? ""));

  const editor = useEditor({
    extensions,
    content: initialContent,
    editable: note.editable,
    editorProps,
    onCreate: ({ editor: ed }) => {
      lastSyncedDocRef.current =
        safeNodeFromMarkdown(ed, note.baseMarkdown) ?? ed.state.doc;
      lastSyncedTitleRef.current = note.baseTitle ?? note.title ?? "";
      lastSyncedProjectRef.current = note.baseProject ?? note.project ?? "";
    },
    onUpdate: ({ editor: ed, transaction }) => {
      if (transaction.getMeta("remoteSync")) {
        emitState(ed);
        return;
      }
      scheduleContentPost(ed);
      emitState(ed);
    },
    onSelectionUpdate: ({ editor: ed }) => emitState(ed),
    onTransaction: ({ editor: ed }) => emitState(ed),
    onFocus: () => reportFocus("editor"),
    onBlur: ({ editor: ed }) => {
      // Safety reset in case iOS WebKit dropped compositionend before blur.
      if (editorComposing.current) {
        clearTimeout(compEndTimer.current);
        editorComposing.current = false;
      }
      flushEditorContent(ed, true);
      if (pendingRemoteRef.current) {
        applyRemoteUpdate(ed, pendingRemoteRef.current);
      }
      reportFocus("none");
    },
  });
  editorRef.current = editor;

  useEffect(() => {
    if (!editor || editor.isDestroyed) return;
    if (editor.isEditable !== note.editable) {
      editor.setEditable(note.editable);
    }
  }, [editor, note.editable]);

  // Only perform full reset on explicit force reload (e.g. discardDraft).
  // Normal remote updates use incremental `applyRemote` so DOM/scroll/IME never flicker.
  useEffect(() => {
    const seq = note.loadSeq ?? 0;
    if (!editor || editor.isDestroyed || appliedLoadSeq.current === seq) return;
    appliedLoadSeq.current = seq;
    if (!note.force) return;
    clearTimeout(changeTimer.current);
    clearTimeout(metaTimer.current);
    dirtyContent.current = false;
    dirtyMeta.current = false;
    pendingRemoteRef.current = null;
    pendingRemoteTitleRef.current = undefined;
    pendingRemoteProjectRef.current = undefined;
    const { from } = editor.state.selection;
    editor.commands.setContent(markdownToNoteDoc(note.markdown ?? ""), {
      emitUpdate: false,
    });
    editor.commands.setTextSelection(
      Math.min(from, editor.state.doc.content.size),
    );
    lastSyncedDocRef.current =
      safeNodeFromMarkdown(editor, note.baseMarkdown) ?? editor.state.doc;
    lastSyncedTitleRef.current = note.baseTitle ?? note.title ?? "";
    lastSyncedProjectRef.current = note.baseProject ?? note.project ?? "";
    if (note.title !== undefined) {
      titleStateRef.current = note.title;
      setTitle(note.title);
    }
    if (note.project !== undefined) {
      projectStateRef.current = note.project;
      setProject(note.project);
    }
    emitState(editor);
    requestAnimationFrame(() => {
      requestAnimationFrame(() => {
        post({ type: "ready", noteId: note.id, loadSeq: seq });
      });
    });
  }, [
    editor,
    note.id,
    note.loadSeq,
    note.force,
    note.markdown,
    note.baseMarkdown,
    note.baseTitle,
    note.baseProject,
    note.title,
    note.project,
    emitState,
  ]);

  useEffect(() => {
    if (!editor) return;
    const dom = editor.view.dom;
    const finishComposition = () => {
      clearTimeout(compEndTimer.current);
      // Defer 1 tick so ProseMirror commits the composed CJK characters first.
      compEndTimer.current = setTimeout(() => {
        editorComposing.current = false;
        if (editor.isDestroyed) return;
        if (pendingRemoteRef.current) {
          applyRemoteUpdate(editor, pendingRemoteRef.current);
        }
        if (dirtyContent.current) {
          scheduleContentPost(editor);
        }
      }, 0);
    };
    const onCompStart = () => {
      clearTimeout(compEndTimer.current);
      editorComposing.current = true;
      clearTimeout(changeTimer.current);
    };
    const onCompEnd = () => {
      finishComposition();
    };
    // Guard against iOS WebKit dropping compositionend (e.g. tapping suggestion bar
    // or switching keyboard), which would otherwise freeze saves permanently.
    const onInput = (event: Event) => {
      const inputEvent = event as InputEvent;
      if (
        editorComposing.current &&
        !inputEvent.isComposing &&
        !editor.view.composing
      ) {
        finishComposition();
      }
    };
    const onClick = (event: MouseEvent) => {
      const target = event.target;
      if (!(target instanceof Element)) return;
      if (target.closest("[data-note-image-handle]")) return;

      const noteLink = target.closest<HTMLElement>("[data-note-link]");
      if (noteLink) {
        const linkedId = noteLink.dataset.noteLink;
        if (linkedId) {
          event.preventDefault();
          event.stopPropagation();
          flushMeta(true);
          flushEditorContent(editor, true);
          post({ type: "openNote", noteId: linkedId });
        }
        return;
      }

      const conversationLink = target.closest<HTMLElement>(
        "[data-conversation-link]",
      );
      if (conversationLink) {
        const sessionId = conversationLink.dataset.conversationLink;
        if (sessionId) {
          event.preventDefault();
          event.stopPropagation();
          flushMeta(true);
          flushEditorContent(editor, true);
          const runId = conversationLink.dataset.conversationRun || undefined;
          const rawRole = conversationLink.dataset.conversationRole;
          const role =
            rawRole === "user" || rawRole === "assistant" ? rawRole : undefined;
          const quote = conversationLink.dataset.conversationQuote || undefined;
          post({
            type: "openConversation",
            sessionId,
            chatId: conversationLink.dataset.conversationChat || undefined,
            kind:
              conversationLink.dataset.conversationKind === "chat"
                ? "chat"
                : "topic",
            ...(runId ? { runId } : {}),
            ...(role ? { role } : {}),
            ...(quote ? { quote } : {}),
          });
        }
        return;
      }

      const assetAnchor = target.closest<HTMLAnchorElement>(
        "figure[data-note-asset] a[href]",
      );
      if (assetAnchor) {
        const figure = assetAnchor.closest<HTMLElement>(
          "figure[data-note-asset]",
        );
        const hash =
          extractAssetHash(figure?.dataset.noteAsset) ??
          extractAssetHash(assetAnchor.getAttribute("href"));
        if (hash) {
          event.preventDefault();
          event.stopPropagation();
          flushMeta(true);
          flushEditorContent(editor, true);
          post({
            type: "openAttachment",
            hash,
            name:
              figure?.dataset.noteAssetName ||
              assetAnchor.getAttribute("download") ||
              assetAnchor.textContent ||
              hash,
          });
          return;
        }
      }

      const boardImg = target.closest<HTMLImageElement>(
        ".note-board-card > img",
      );
      if (boardImg) {
        const hash = extractAssetHash(boardImg.getAttribute("src"));
        event.preventDefault();
        event.stopPropagation();
        post({
          type: "previewImage",
          hash: hash ?? null,
          src: boardImg.currentSrc || boardImg.src || "",
          alt: boardImg.alt || "画板",
        });
        return;
      }

      const img = target.closest<HTMLImageElement>(
        "figure[data-note-image] > img, img[data-markdown-src]",
      );
      if (img) {
        const figure = img.closest<HTMLElement>("figure[data-note-image]");
        const canPreviewWhileEditing =
          !editableRef.current ||
          lastFocusTarget.current !== "editor" ||
          !figure ||
          figure.classList.contains("ProseMirror-selectednode");
        if (canPreviewWhileEditing) {
          const hash =
            extractAssetHash(figure?.dataset.noteAsset) ??
            extractAssetHash(img.dataset.markdownSrc) ??
            extractAssetHash(img.getAttribute("src"));
          event.preventDefault();
          event.stopPropagation();
          post({
            type: "previewImage",
            hash: hash ?? null,
            src: img.currentSrc || img.src || "",
            alt: img.alt || "图片",
          });
        }
      }
    };
    dom.addEventListener("compositionstart", onCompStart);
    dom.addEventListener("compositionend", onCompEnd);
    dom.addEventListener("input", onInput);
    dom.addEventListener("click", onClick);
    return () => {
      clearTimeout(compEndTimer.current);
      clearTimeout(changeTimer.current);
      clearTimeout(metaTimer.current);
      dom.removeEventListener("compositionstart", onCompStart);
      dom.removeEventListener("compositionend", onCompEnd);
      dom.removeEventListener("input", onInput);
      dom.removeEventListener("click", onClick);
    };
  }, [editor, flushEditorContent, flushMeta, scheduleContentPost, applyRemoteUpdate]);

  const doc = editor?.state.doc;
  const indexed = editor
    ? noteTaskIndex.getState(editor.state)?.blocks
    : undefined;
  const agentNames = useMemo(
    () => new Map(agentList.map(({ id, name }) => [id, name])),
    [agentList],
  );

  const lines = useMemo<TaskLine[]>(() => {
    if (!doc) return [];
    return (indexed ?? []).map((block) => {
      const execution = block.id ? executionsMap.get(block.id) : undefined;
      const workflow = block.id ? workflowsMap.get(block.id) : undefined;
      const status = taskStatus(block, execution, workflow);
      const executionAgentId = execution?.agentId;
      const agentId = executionAgentId ?? block.agentId;
      const oneClickAgentId = note.handover?.oneClick
        ? taskDispatchAgent(availableAgents, block.agentId, note.handover)?.id
        : undefined;
      const linked = !!execution || status === "closed";
      const busy =
        !note.editable ||
        status === "closed" ||
        (!!execution &&
          (active(execution.status) || execution.status === "queued"));
      return {
        ...block,
        oneClickAgentId,
        sending: false,
        owner: agentId ? agentNames.get(agentId) : undefined,
        executionAgentId,
        linked,
        busy,
        status,
      };
    });
  }, [
    doc,
    indexed,
    executionsMap,
    workflowsMap,
    note.handover,
    note.editable,
    availableAgents,
    agentNames,
  ]);

  const handleTaskAction = useCallback(
    (action: "open" | "check", pos: number) => {
      if (!editor || editor.isDestroyed || editor.view.composing) return;
      const current = noteTaskIndex
        .getState(editor.state)
        ?.blocks.find((item) => item.pos === pos);
      const decorated =
        current && lines.find((item) => item.paragraph === current.paragraph);
      if (!current || !decorated) return;
      const line = { ...decorated, ...current };

      if (action === "check") {
        if (note.editable && line.checkbox && !line.busy) {
          toggleTaskDone(editor, line, !line.done);
          dirtyContent.current = true;
          flushEditorContent(editor, true);
        }
        return;
      }

      if (!line.title && !line.linked) return;
      if (line.linked || line.done) {
        if (!line.id) return;
        flushMeta(true);
        flushEditorContent(editor, true);
        post({
          type: "taskAction",
          mode: "detail",
          taskId: line.id,
          title: line.title,
          done: line.done,
          agentId: line.agentId ?? null,
        });
        return;
      }

      if (!note.editable) return;
      const id = line.id ?? setTaskMarker(editor, line, false, false);
      if (!line.id) {
        dirtyContent.current = true;
      }
      flushMeta(true);
      flushEditorContent(editor, true);
      post({
        type: "taskAction",
        mode: "handover",
        taskId: id,
        title: line.title,
        prompt: mobileTaskPrompt(line),
        images: taskImages(line),
        done: line.done,
        agentId: line.agentId ?? null,
        oneClickAgentId: line.oneClickAgentId ?? null,
      });
    },
    [editor, lines, note.editable, flushEditorContent, flushMeta],
  );

  useTaskControls({
    editor,
    doc,
    lines,
    active: note.editable ? selectionState.pos : undefined,
    loadingHandover: false,
    mobile: true,
    onAction: (action, pos) => handleTaskAction(action, pos),
    t,
  });

  useEffect(() => {
    if (!editor) return;
    window.leverNote.applyRemote = (update) => {
      applyRemoteUpdate(editor, update);
    };
    window.leverNote.ackSave = (ack) => {
      if (editor.isDestroyed) return;
      const savedDoc = safeNodeFromMarkdown(editor, ack.savedMarkdown);
      const sentDoc = safeNodeFromMarkdown(editor, ack.sentMarkdown);
      const docMatchesSent = !sentDoc || editor.state.doc.eq(sentDoc);
      const metaMatchesSent =
        (ack.sentTitle === undefined ||
          normalizeMobileNoteTitle(ack.sentTitle) ===
            normalizeMobileNoteTitle(titleStateRef.current)) &&
        (ack.sentProject === undefined ||
          normalizeMobileNoteProject(ack.sentProject) ===
            normalizeMobileNoteProject(projectStateRef.current));

      const action = classifySaveAck({
        seq: ack.seq,
        lastAckSeq: lastAckSeqRef.current,
        merged: ack.merged,
        dirtyContent: dirtyContent.current,
        dirtyMeta: dirtyMeta.current,
        ackClientEditGen: ack.clientEditGen,
        ackSessionId: ack.clientSessionId,
        currentEditGen: editGenRef.current,
        currentSessionId: sessionIdRef.current,
        docMatchesSent,
        metaMatchesSent,
      });

      if (action === "ignore") return;
      if (ack.seq && ack.seq > lastAckSeqRef.current) {
        lastAckSeqRef.current = ack.seq;
      }

      if (action === "advance-only") {
        // Pure ACK of our own submitted snapshot S1: never touch editor DOM or
        // run applyRemoteUpdate; only advance the synced baseline to S1.
        if (savedDoc ?? sentDoc) {
          lastSyncedDocRef.current = savedDoc ?? sentDoc;
        }
        if (ack.sentTitle !== undefined || ack.title !== undefined) {
          lastSyncedTitleRef.current =
            ack.sentTitle ?? ack.title ?? lastSyncedTitleRef.current;
        }
        if (ack.sentProject !== undefined || ack.project !== undefined) {
          lastSyncedProjectRef.current =
            ack.sentProject ?? ack.project ?? lastSyncedProjectRef.current;
        }
        return;
      }

      if (action === "apply-merged-clean") {
        // Server merged concurrent remote lines and no newer local typing happened during RTT.
        if (savedDoc && !editor.state.doc.eq(savedDoc)) {
          if (editorComposing.current || editor.view.composing) {
            pendingRemoteRef.current = coalescePendingRemoteUpdate(
              pendingRemoteRef.current,
              {
                version: ack.version,
                title: ack.title,
                project: ack.project,
                markdown: ack.savedMarkdown!,
                baseMarkdown: ack.sentMarkdown,
                baseTitle: ack.sentTitle,
                baseProject: ack.sentProject,
              },
            );
            return;
          }
          applyMinimalStep(editor, savedDoc);
          emitState(editor);
        }
        lastSyncedDocRef.current = savedDoc ?? editor.state.doc;
        applyExternalMetaFields({
          title: ack.title,
          project: ack.project,
          baseTitle: ack.sentTitle,
          baseProject: ack.sentProject,
        });
        return;
      }

      // action === "rebase-merged": server merged concurrent remote edits AND newer local
      // typing happened during RTT. Rebase onto savedMarkdown using `sentMarkdown` (S1) as base.
      if (savedDoc && ack.savedMarkdown !== undefined) {
        applyRemoteUpdate(editor, {
          version: ack.version,
          title: ack.title,
          project: ack.project,
          markdown: ack.savedMarkdown,
          baseMarkdown: ack.sentMarkdown,
          baseTitle: ack.sentTitle,
          baseProject: ack.sentProject,
        });
      }
    };
    window.leverNote.replace = (markdown) => {
      applyRemoteUpdate(editor, { markdown });
    };
    window.leverNote.flush = () => {
      flushMeta(true);
      flushEditorContent(editor, true);
    };
    window.leverNote.command = (command) => {
      if (command.name === "blur") {
        flushMeta(true);
        flushEditorContent(editor, true);
        editor.commands.blur();
        if (document.activeElement instanceof HTMLElement) {
          document.activeElement.blur();
        }
        reportFocus("none");
        return;
      }
      const chain = editor.chain().focus();
      switch (command.name) {
        case "mark":
          chain.toggleMark(command.mark).run();
          break;
        case "block":
          if (command.block === "task" && toggleTaskCheckboxesOff(editor)) {
            editor.commands.focus();
          } else if (command.block !== "noteWhiteboard") {
            chain.setNoteBlock(command.block, true).run();
          }
          break;
        case "undo":
          chain.undo().run();
          break;
        case "redo":
          chain.redo().run();
          break;
        case "agent":
          chain.insertContent(agentMentionContent(command.agent)).run();
          break;
        case "asset":
          chain.insertContent({ type: "noteAsset", attrs: command.asset }).run();
          break;
      }
      dirtyContent.current = true;
      flushEditorContent(editor, true);
      emitState(editor);
    };
    emitState(editor);
  }, [
    editor,
    emitState,
    flushEditorContent,
    flushMeta,
    reportFocus,
    applyRemoteUpdate,
    applyExternalMetaFields,
  ]);

  // Signal native layer once ProseMirror has actually painted its first frame for this note.
  useEffect(() => {
    if (!editor) return;
    let cancelled = false;
    let raf2 = 0;
    const raf1 = requestAnimationFrame(() => {
      raf2 = requestAnimationFrame(() => {
        if (!cancelled) {
          post({ type: "ready", noteId: note.id });
        }
      });
    });
    return () => {
      cancelled = true;
      cancelAnimationFrame(raf1);
      cancelAnimationFrame(raf2);
    };
  }, [editor, note.id]);

  const showProjectRow = note.editable || project.trim().length > 0;

  return (
    <NoteAgentsContext.Provider value={agentsMap}>
      <div className="tasks-frame mobile-note-shell">
        <header
          ref={headerAnchorRef}
          className="mobile-note-doc-header"
          onFocusCapture={() => reportFocus("meta")}
          onBlurCapture={() => {
            flushMeta(true);
            if (pendingRemoteTitleRef.current !== undefined || pendingRemoteProjectRef.current !== undefined) {
              const deferredTitle = pendingRemoteTitleRef.current;
              const deferredProject = pendingRemoteProjectRef.current;
              pendingRemoteTitleRef.current = undefined;
              pendingRemoteProjectRef.current = undefined;
              applyExternalMetaFields({
                title: deferredTitle,
                project: deferredProject,
              });
            }
            reportFocus("none");
          }}
        >
          <textarea
            ref={titleRef}
            rows={1}
            maxLength={100}
            className="mobile-note-title-input"
            placeholder={t("tasks.noteTitle")}
            aria-label={t("tasks.noteTitle")}
            value={title}
            readOnly={!note.editable}
            onCompositionStart={() => {
              titleComposing.current = true;
            }}
            onCompositionEnd={(e) => {
              titleComposing.current = false;
              const next = e.currentTarget.value.replace(/[\r\n]+/g, " ");
              titleStateRef.current = next;
              setTitle(next);
              if (
                pendingRemoteTitleRef.current !== undefined &&
                normalizeMobileNoteTitle(next) ===
                  normalizeMobileNoteTitle(lastSyncedTitleRef.current)
              ) {
                const deferred = pendingRemoteTitleRef.current;
                pendingRemoteTitleRef.current = undefined;
                applyExternalMetaFields({ title: deferred });
              } else {
                scheduleMetaPost(next, projectStateRef.current);
              }
            }}
            onChange={(e) => {
              const next = e.target.value.replace(/[\r\n]+/g, " ");
              setTitle(next);
              if (!titleComposing.current) {
                scheduleMetaPost(next, project);
              }
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                e.preventDefault();
                flushMeta(true);
                editor?.commands.focus("start");
              }
            }}
          />

          {showProjectRow && (
            <label className="mobile-note-project-row">
              <span className="mobile-note-project-hash" aria-hidden="true">
                #
              </span>
              <input
                ref={projectRef}
                type="text"
                maxLength={60}
                className="mobile-note-project-input"
                placeholder={t("tasks.noteProject")}
                value={project}
                readOnly={!note.editable}
                onCompositionStart={() => {
                  projectComposing.current = true;
                }}
                onCompositionEnd={(e) => {
                  projectComposing.current = false;
                  const next = e.currentTarget.value;
                  projectStateRef.current = next;
                  setProject(next);
                  if (
                    pendingRemoteProjectRef.current !== undefined &&
                    normalizeMobileNoteProject(next) ===
                      normalizeMobileNoteProject(lastSyncedProjectRef.current)
                  ) {
                    const deferred = pendingRemoteProjectRef.current;
                    pendingRemoteProjectRef.current = undefined;
                    applyExternalMetaFields({ project: deferred });
                  } else {
                    scheduleMetaPost(titleStateRef.current, next);
                  }
                }}
                onChange={(e) => {
                  const next = e.target.value;
                  setProject(next);
                  if (!projectComposing.current) {
                    scheduleMetaPost(title, next);
                  }
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                    e.preventDefault();
                    flushMeta(true);
                    editor?.commands.focus("start");
                  }
                }}
              />
            </label>
          )}
        </header>

        <EditorContent
          editor={editor}
          className="task-note-editor mobile-note-editor"
        />
      </div>
    </NoteAgentsContext.Provider>
  );
}

function App() {
  const [note, setNote] = useState<Load>();
  const current = useRef<string>(undefined);
  const loadSeq = useRef(0);
  const syncMetaRef = useRef<((meta: SyncMeta) => void) | null>(null);

  useEffect(() => {
    const applyDark = (dark: boolean) => {
      document.documentElement.classList.toggle("dark", dark);
      document.documentElement.classList.toggle("light", !dark);
      document.documentElement.style.colorScheme = dark ? "dark" : "light";
    };

    window.leverNote.setDark = (dark: boolean) => {
      applyDark(dark);
    };

    window.leverNote.clear = () => {
      current.current = undefined;
      setNote(undefined);
      window.scrollTo(0, 0);
    };

    window.leverNote.setBottomInset = (px: number) => {
      const safe = Number.isFinite(px) && px > 0 ? Math.round(px) : 0;
      document.documentElement.style.setProperty(
        "--mobile-keyboard-inset",
        `${safe}px`,
      );
    };

    window.leverNote.load = (next) => {
      applyDark(next.dark);
      if (next.locale) applyLocale(next.locale);
      const seq = ++loadSeq.current;
      if (current.current === next.id && !next.force) {
        // Same note without force reset: apply metadata + incremental remote patch only!
        setNote((prev) =>
          prev
            ? {
                ...prev,
                editable: next.editable,
                dark: next.dark,
                locale: next.locale ?? prev.locale,
                agents: next.agents,
                executions: next.executions,
                workflows: next.workflows,
                handover: next.handover,
              }
            : { ...next, loadSeq: seq },
        );
        window.leverNote.applyRemote({
          version: next.version,
          title: next.title,
          project: next.project,
          markdown: next.markdown,
          baseMarkdown: next.baseMarkdown,
          baseTitle: next.baseTitle,
          baseProject: next.baseProject,
        });
        return;
      }
      current.current = next.id;
      setNote({ ...next, loadSeq: seq });
    };

    window.leverNote.sync = (meta) => {
      if (meta.dark !== undefined) applyDark(meta.dark);
      if (meta.locale !== undefined) applyLocale(meta.locale);
      syncMetaRef.current?.(meta);
      setNote((prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          ...(meta.title !== undefined ? { title: meta.title } : {}),
          ...(meta.project !== undefined ? { project: meta.project } : {}),
          ...(meta.editable !== undefined ? { editable: meta.editable } : {}),
          ...(meta.dark !== undefined ? { dark: meta.dark } : {}),
          ...(meta.agents !== undefined ? { agents: meta.agents } : {}),
          ...(meta.executions !== undefined
            ? { executions: meta.executions }
            : {}),
          ...(meta.workflows !== undefined
            ? { workflows: meta.workflows }
            : {}),
          ...(meta.handover !== undefined ? { handover: meta.handover } : {}),
        };
      });
    };

    window.leverNote.resolveAsset = (requestId, asset, error) => {
      const pending = pendingAssetUploads.get(requestId);
      if (!pending) return;
      pendingAssetUploads.delete(requestId);
      if (asset) {
        pending.resolve(asset);
      } else {
        pending.reject(new Error(error || "附件保存失败"));
      }
    };

    post({ type: "loaded" });
  }, []);

  const handleMetaEdited = useCallback((title: string, project: string) => {
    setNote((prev) => (prev ? { ...prev, title, project } : prev));
  }, []);

  return note ? (
    <NoteEditor
      key={note.id}
      note={note}
      onMetaEdited={handleMetaEdited}
      syncMetaRef={syncMetaRef}
    />
  ) : null;
}

window.leverNote = {
  load() {},
  applyRemote() {},
  ackSave() {},
  sync() {},
  replace() {},
  command() {},
  flush() {},
  clear() {},
  setDark() {},
  setBottomInset() {},
  resolveAsset() {},
};
ReactDOM.createRoot(document.getElementById("root")!).render(<App />);
