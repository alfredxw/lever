import { queryOptions, type QueryClient } from "@tanstack/react-query";
import { useEffect, useSyncExternalStore } from "react";
import { toast } from "sonner";
import { APIError, clientApi } from "@/api/client";
import { useHost } from "@/api/hostContext";
import type { FileContent, FileWrite, Root } from "@/api/types.gen";
import i18n from "@/i18n";
import { guardUnsavedWork } from "@/lib/autoSave";
import { absoluteFilePath, type DirectorySelection } from "./filePaths";
import {
  fileEndpoint,
  fileReadOnly,
  fileScopeKey,
  fileSourceKey,
  skillEntry,
  type FileSource,
} from "./fileSource";

type FileTarget = {
  source: FileSource;
  root: Root;
  path: string;
};
export type ExternalFileChangeKind = "modified" | "removed";
type Draft = {
  base: FileContent;
  content: string;
  saving: boolean;
  reloading?: boolean;
  externalChange?: ExternalFileChangeKind;
  error: unknown;
};
type SaveSession = {
  hostId: string;
  client: QueryClient;
  target: FileTarget;
  draft: Draft;
  timer?: ReturnType<typeof setTimeout>;
};

const selfSaveEchoWindowMs = 1500;
const recentSelfSaves = new Map<string, number>();

function recordSelfSave(key: string) {
  const now = Date.now();
  recentSelfSaves.set(key, now);
  if (recentSelfSaves.size > 128) {
    for (const [entryKey, at] of recentSelfSaves) {
      if (now - at > selfSaveEchoWindowMs * 2) {
        recentSelfSaves.delete(entryKey);
      }
    }
  }
}

export function isRecentSelfSave(
  target: FileTarget,
  hostId: string,
  now = Date.now(),
): boolean {
  const at = recentSelfSaves.get(keyFor(target, hostId));
  return at !== undefined && now - at <= selfSaveEchoWindowMs;
}

// Sessions outlive the visible panel: switching files never cancels a save or
// loses a failed draft. Every surface of a file shares one ordered write queue.
const sessions = new Map<string, SaveSession>();
const listeners = new Set<() => void>();
let changing: DirectorySelection | undefined;
const within = (target: DirectorySelection, parent: DirectorySelection) => {
  const path = absoluteFilePath(target).replaceAll("\\", "/");
  const base = absoluteFilePath(parent).replaceAll("\\", "/");
  return path === base || path.startsWith(`${base}/`);
};

// A move/delete must not strand an autosave at the old path. Keep failed drafts
// intact and make affected editors read-only until the filesystem call finishes.
export async function withFileOperation<T>(
  target: DirectorySelection,
  run: () => Promise<T>,
) {
  if (changing) throw new Error(i18n.t("files.operationPending"));
  if (
    Array.from(sessions.values()).some((session) =>
      within(session.target, target),
    )
  )
    throw new Error(i18n.t("files.unsavedOperation"));
  changing = target;
  notify();
  try {
    return await run();
  } finally {
    changing = undefined;
    notify();
  }
}
const notify = () => listeners.forEach((listener) => listener());
const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
};
const keyFor = (target: FileTarget, hostId?: string) =>
  hostId ? `${hostId}:${absoluteFilePath(target)}` : absoluteFilePath(target);
const fileQueryKey = (target: FileTarget) =>
  [
    "file",
    keyFor(target),
    fileSourceKey(target.source),
    target.root.id,
    fileScopeKey(target.source),
  ] as const;
export const fileURL = ({ source, root, path }: FileTarget) =>
  source.kind === "host"
    ? `/host-file?${new URLSearchParams({ path: absoluteFilePath({ root, path }) })}`
    : fileEndpoint(source, "file", { root: root.id, rootPath: root.path, path });

const readFile = (client: QueryClient, target: FileTarget, signal?: AbortSignal) =>
  clientApi<FileContent>(client, fileURL(target), undefined, undefined, signal);

export const fileContentQuery = (target: FileTarget) =>
  queryOptions({
    queryKey: fileQueryKey(target),
    queryFn: ({ client, signal }) => readFile(client, target, signal),
    retry: (count, error) =>
      !(
        (error instanceof APIError && error.status === 415) ||
        isDirectoryError(error)
      ) && count < 1,
  });

export function isDirectoryError(error: unknown) {
  return error instanceof APIError && error.code === "file_is_directory";
}

async function cacheFile(
  client: QueryClient,
  target: FileTarget,
  file: FileContent,
) {
  const sameFile = { queryKey: ["file", keyFor(target)] };
  await client.cancelQueries(sameFile);
  client.setQueriesData<FileContent>(sameFile, (previous) =>
    previous ? { ...file, path: previous.path } : previous,
  );
  client.setQueryData(fileQueryKey(target), file);
}

export const fileCacheKeyPrefix = (target: FileTarget) =>
  ["file", keyFor(target)] as const;

export function markFileExternallyChanged(
  hostId: string,
  target: FileTarget,
  kind: ExternalFileChangeKind,
): "dirty" | "self" | "clean" {
  const key = keyFor(target, hostId);
  const session = sessions.get(key);
  if (session?.draft.saving || isRecentSelfSave(target, hostId)) {
    return "self";
  }
  if (!session) {
    return "clean";
  }
  clearTimeout(session.timer);
  session.timer = undefined;
  if (session.draft.externalChange !== kind) {
    session.draft = { ...session.draft, externalChange: kind };
    notify();
  }
  return "dirty";
}

export function isFileConflict(error: unknown) {
  return error instanceof APIError && error.code === "file_conflict";
}

export function fileSaveError(error: unknown) {
  return isFileConflict(error)
    ? i18n.t("files.conflict")
    : error instanceof Error
      ? error.message
      : String(error);
}

async function save(session: SaveSession) {
  if (
    session.draft.saving ||
    session.draft.reloading ||
    session.draft.externalChange ||
    isFileConflict(session.draft.error)
  )
    return;
  clearTimeout(session.timer);
  const { target, client, hostId } = session;
  const key = keyFor(target, hostId);
  const contents = session.draft.content;
  const input: FileWrite = {
    content: contents,
    version: session.draft.base.version,
    rootPath: target.root.path,
  };
  session.draft = { ...session.draft, saving: true, error: null };
  notify();
  try {
    recordSelfSave(key);
    const saved = await clientApi<FileContent>(
      client,
      fileURL(target),
      input,
      "PUT",
    );
    recordSelfSave(key);
    await cacheFile(client, target, saved);
    session.draft = { ...session.draft, base: saved, saving: false };
    if (session.draft.content === contents) sessions.delete(key);
    notify();
    void client.invalidateQueries({ queryKey: ["diff"] });
    void client.invalidateQueries({ queryKey: ["git-summary"] });
    void client.invalidateQueries({
      queryKey: ["file-search", fileSourceKey(target.source)],
    });
    void client.invalidateQueries({
      queryKey: ["files", fileSourceKey(target.source), target.root.id],
    });
    if (
      target.path.split("/").at(-1)?.toLowerCase() === skillEntry.toLowerCase()
    )
      void client.invalidateQueries({ queryKey: ["skills"] });
    // Typing during the request must be saved against its confirmed version.
    if (sessions.has(key)) void save(session);
  } catch (error) {
    session.draft = { ...session.draft, saving: false, error };
    notify();
    if (!isFileConflict(error)) {
      toast.error(i18n.t("files.saveFailed", { path: target.path }), {
        description: fileSaveError(error),
      });
    }
  }
}

export function useFileDraft(target: FileTarget, source?: FileContent) {
  const host = useHost();
  const key = keyFor(target, host.id);
  const readOnly = fileReadOnly(target.source);
  const draft = useSyncExternalStore(subscribe, () =>
    readOnly ? undefined : sessions.get(key)?.draft,
  );
  const changingFile = useSyncExternalStore(
    subscribe,
    () => !!changing && within(target, changing),
  );
  return {
    draft,
    changingFile,
    change(content: string) {
      if (readOnly || (changing && within(target, changing))) return;
      let session = sessions.get(key);
      const base = session?.draft.base ?? source;
      if (!base || base.truncated) return;
      if (content === (session?.draft.content ?? base.content)) return;
      if (!session) {
        session = {
          hostId: host.id,
          client: host.client,
          target,
          draft: { base, content, saving: false, error: null },
        };
        sessions.set(key, session);
      } else {
        session.draft = { ...session.draft, content };
      }
      clearTimeout(session.timer);
      if (!session.draft.saving && !session.draft.reloading) {
        if (
          content === session.draft.base.content &&
          !session.draft.externalChange &&
          !isFileConflict(session.draft.error)
        ) {
          sessions.delete(key);
        } else if (!session.draft.error && !session.draft.externalChange) {
          const pending = session;
          session.timer = setTimeout(() => void save(pending), 500);
        }
      }
      notify();
    },
    save() {
      if (readOnly) return;
      const session = sessions.get(key);
      if (session) void save(session);
    },
    async reload() {
      if (readOnly) return;
      const session = sessions.get(key);
      if (!session || session.draft.saving || session.draft.reloading) return;
      clearTimeout(session.timer);
      const previous = session.draft;
      const requested = {
        ...previous,
        reloading: true,
        externalChange: undefined,
        error: null,
      };
      session.draft = requested;
      notify();
      try {
        const fresh = await readFile(session.client, session.target);
        if (fresh.truncated) throw new Error(i18n.t("files.truncated"));
        await cacheFile(session.client, session.target, fresh);
        // A second editor may have supplied a newer draft while the read ran.
        if (session.draft === requested) sessions.delete(key);
      } catch (error) {
        session.draft = {
          ...session.draft,
          error: previous.error,
          externalChange:
            session.draft.externalChange ?? previous.externalChange,
        };
        throw error;
      } finally {
        session.draft = { ...session.draft, reloading: false };
        // A failed read must never reschedule the text the user discarded.
        if (
          sessions.get(key) === session &&
          session.draft.content !== requested.content &&
          !session.draft.error &&
          !session.draft.externalChange
        ) {
          session.timer = setTimeout(() => void save(session), 500);
        }
        notify();
      }
    },
  };
}

export function useUnsavedFileWarning() {
  useEffect(() => guardUnsavedWork(() => sessions.size > 0), []);
}
