import type { QueryClient } from "@tanstack/react-query";
import { hasNodeBlobFetcher } from "@/api/client";
import { currentWindow, isDesktopApp } from "@/api/desktop";
import {
  buildCloudNoteUrl,
  buildHtmlPopoutTarget,
  buildMediaPopoutTarget,
  buildNotePopoutTarget,
  isRemoteApiPath,
  isSafeHtmlPopoutSrc,
  isSafeMediaPopoutSrc,
  isSafeNoteId,
  popoutBrowserWindowName,
  type HtmlPopoutPayload,
  type MediaPopoutItem,
  type MediaPopoutPayload,
  type NotePopoutPayload,
  type PopoutTarget,
} from "./popoutModel";

const MAX_INLINE_BLOB_BYTES = 8 * 1024 * 1024;

export function canOpenPopoutForSrc(src: string | undefined): boolean {
  if (!src) return false;
  if (isDesktopApp()) {
    return (
      src.startsWith("blob:") ||
      isSafeHtmlPopoutSrc(src) ||
      isSafeMediaPopoutSrc(src)
    );
  }
  // In Cloud Web E2EE mode, remote node blobs require the opener tab's
  // in-memory E2EE tunnel and cannot be fetched directly by a separate tab.
  if (hasNodeBlobFetcher() && isRemoteApiPath(src)) {
    return false;
  }
  return (
    src.startsWith("blob:") ||
    isSafeHtmlPopoutSrc(src) ||
    isSafeMediaPopoutSrc(src)
  );
}

async function blobUrlToDataUrl(blobUrl: string): Promise<string | null> {
  try {
    const res = await fetch(blobUrl);
    if (!res.ok) return null;
    const blob = await res.blob();
    if (!blob.type.startsWith("image/") || blob.size > MAX_INLINE_BLOB_BYTES) {
      return null;
    }
    return await new Promise<string | null>((resolve) => {
      const reader = new FileReader();
      reader.onload = () =>
        resolve(typeof reader.result === "string" ? reader.result : null);
      reader.onerror = () => resolve(null);
      reader.readAsDataURL(blob);
    });
  } catch {
    return null;
  }
}

async function resolveMediaItemsForPopout(
  items: readonly MediaPopoutItem[],
): Promise<MediaPopoutItem[]> {
  return Promise.all(
    items.map(async (item) => {
      if (!item.src.startsWith("blob:")) return item;
      const converted = await blobUrlToDataUrl(item.src);
      return converted ? { ...item, src: converted } : item;
    }),
  );
}

async function launchPopout(target: PopoutTarget): Promise<boolean> {
  if (isDesktopApp()) {
    await currentWindow.openAuxiliary({
      kind: target.kind,
      key: target.key,
      title: target.title,
      path: target.path,
    });
    return true;
  }
  const width = target.kind === "html" ? 1120 : target.kind === "note" ? 820 : 960;
  const height = target.kind === "html" ? 780 : target.kind === "note" ? 760 : 720;
  const win = window.open(
    target.path,
    popoutBrowserWindowName(target.key),
    `popup=yes,width=${width},height=${height}`,
  );
  if (!win) return false;
  try {
    win.focus();
  } catch {
    // Ignore cross-context focus restrictions.
  }
  return true;
}

export async function openHtmlPopout(
  payload: HtmlPopoutPayload,
): Promise<boolean> {
  const active = payload.items[payload.index];
  if (!active || !canOpenPopoutForSrc(active.src)) return false;
  const target = buildHtmlPopoutTarget(payload);
  if (!target) return false;
  return launchPopout(target);
}

export async function openMediaPopout(
  payload: MediaPopoutPayload,
): Promise<boolean> {
  const active = payload.items[payload.index];
  if (!active || !canOpenPopoutForSrc(active.src)) return false;
  const resolvedItems = await resolveMediaItemsForPopout(payload.items);
  const target = buildMediaPopoutTarget({
    items: resolvedItems,
    index: payload.index,
  });
  if (!target) return false;
  return launchPopout(target);
}

export function canOpenNotePopout(noteId: string | undefined): boolean {
  return isSafeNoteId(noteId);
}

export async function openNotePopout(
  payload: NotePopoutPayload & { client?: QueryClient },
): Promise<boolean> {
  if (!isSafeNoteId(payload.noteId)) return false;
  // Dynamically load flushNoteEdits so HTML/media callers never pull the
  // TipTap/ProseMirror note bundle into the eager main chat chunk.
  const { flushNoteEdits } = await import("@/features/tasks/useTaskNote");
  // Flush any pending unsaved edits before opening the separate window so
  // the new window always loads the latest document without losing keystrokes.
  await flushNoteEdits(payload.noteId, payload.client);

  if (!isDesktopApp() && hasNodeBlobFetcher()) {
    const target = buildNotePopoutTarget(payload);
    const cloudUrl = buildCloudNoteUrl(payload, window.location);
    if (!target || !cloudUrl) return false;
    const win = window.open(cloudUrl, popoutBrowserWindowName(target.key));
    if (!win) return false;
    try {
      win.focus();
    } catch {
      // Ignore cross-context focus restrictions.
    }
    return true;
  }

  const target = buildNotePopoutTarget(payload);
  if (!target) return false;
  return launchPopout(target);
}
