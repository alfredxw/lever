import { useSyncExternalStore } from "react";

export type BoardDisplayMode = "board" | "list";

export const boardDisplayStorageKey = "lever:tasks:board-display";

type DisplayMap = Record<string, BoardDisplayMode>;

const listeners = new Set<() => void>();
let listeningStorage = false;
let cacheRaw: string | null | undefined;
let cacheMap: DisplayMap = {};

function emit() {
  listeners.forEach((listener) => listener());
}

function parseDisplayMap(raw: string | null): DisplayMap {
  if (!raw) return {};
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return {};
    }
    const result: DisplayMap = {};
    for (const [key, value] of Object.entries(
      parsed as Record<string, unknown>,
    )) {
      if (value === "board" || value === "list") {
        result[key] = value;
      }
    }
    return result;
  } catch {
    return {};
  }
}

function readDisplayMap(): DisplayMap {
  if (typeof localStorage === "undefined") return cacheMap;
  try {
    const raw = localStorage.getItem(boardDisplayStorageKey);
    if (raw !== cacheRaw) {
      cacheRaw = raw;
      cacheMap = parseDisplayMap(raw);
    }
    return cacheMap;
  } catch {
    return cacheMap;
  }
}

function writeDisplayMap(next: DisplayMap) {
  cacheMap = next;
  const serialized = Object.keys(next).length ? JSON.stringify(next) : null;
  cacheRaw = serialized;
  if (typeof localStorage !== "undefined") {
    try {
      if (serialized === null) localStorage.removeItem(boardDisplayStorageKey);
      else localStorage.setItem(boardDisplayStorageKey, serialized);
    } catch {
      /* Keep the choice in memory in restricted webviews. */
    }
  }
  emit();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  if (!listeningStorage && typeof window !== "undefined") {
    listeningStorage = true;
    window.addEventListener("storage", (event) => {
      if (event.storageArea !== localStorage) return;
      if (event.key !== null && event.key !== boardDisplayStorageKey) return;
      cacheRaw = undefined;
      emit();
    });
  }
  return () => {
    listeners.delete(listener);
  };
}

export function boardViewStorageKey({
  activePreset,
  viewId,
}: {
  activePreset?: boolean;
  viewId?: string;
}): string {
  if (activePreset) return "active";
  if (viewId) return `view:${viewId}`;
  return "all";
}

export function getBoardDisplayMode(
  viewKey: string,
  defaultMode: BoardDisplayMode = "board",
): BoardDisplayMode {
  return readDisplayMap()[viewKey] ?? defaultMode;
}

export function setBoardDisplayMode(viewKey: string, mode: BoardDisplayMode) {
  const current = readDisplayMap();
  if (current[viewKey] === mode) return;
  writeDisplayMap({ ...current, [viewKey]: mode });
}

export function deleteBoardDisplayMode(viewKey: string) {
  const current = readDisplayMap();
  if (!(viewKey in current)) return;
  const next = { ...current };
  delete next[viewKey];
  writeDisplayMap(next);
}

export function resetBoardDisplayCacheForTests() {
  cacheRaw = undefined;
  cacheMap = {};
}

export function useBoardDisplayMode(
  viewKey: string,
  defaultMode: BoardDisplayMode = "board",
): [BoardDisplayMode, (mode: BoardDisplayMode) => void] {
  const mode = useSyncExternalStore<BoardDisplayMode>(
    subscribe,
    () => getBoardDisplayMode(viewKey, defaultMode),
    () => defaultMode,
  );
  return [mode, (next: BoardDisplayMode) => setBoardDisplayMode(viewKey, next)];
}
