import type { PermissionInfo } from "@/api/types.gen";
import type { SpeedTier } from "@/features/runtime/speed";
import type { Pane } from "./workspacePanes";

export type ComposerDirectoryChoice = {
  id: string | undefined;
  label: string;
  detail?: string;
  selected: boolean;
};

export type ComposerCommandSnapshot = {
  agentId: string;
  provider: string;
  providerType?: string;
  modelId: string;
  modelName: string;
  effort: string;
  efforts: readonly string[];
  speed: SpeedTier;
  speeds: readonly SpeedTier[];
  permission: string;
  permissionActiveValue?: string;
  permissionNextTurn: boolean;
  permissionPending: boolean;
  permissionMutable: boolean;
  permissions: readonly PermissionInfo[];
  legacyPermissions: readonly PermissionInfo[];
  permissionNextTurnOnly: (permissionId: string) => boolean;
  canPickDirectory: boolean;
  directories: readonly ComposerDirectoryChoice[];
  comparisonMode: boolean;
  canCompare: boolean;
  canSaveDraft: boolean;
  canRecallDraft: boolean;
  archived: boolean;
  sending: boolean;
  empty: boolean;
  running: boolean;
  canPause: boolean;
  cancelling: boolean;
  interruptLabel: string;
};

export type ComposerCommandHandle = {
  element: () => HTMLElement | null;
  snapshot: () => ComposerCommandSnapshot;
  openModelPicker: (focusEffort?: boolean) => void;
  openPermissionMenu: () => void;
  setEffort: (effort: string) => void;
  setSpeed: (speed: SpeedTier) => void;
  setPermission: (permission: string) => void;
  setDirectory: (workingCopyId: string | undefined) => void;
  toggleComparison: () => void;
  saveDraft: () => void;
  openDrafts: () => void;
  stopRun: () => void;
  focusInput: () => void;
};

export type TerminalCommandHandle = {
  element: () => HTMLElement | null;
  canSplit: () => boolean;
  canClose: () => boolean;
  splitRight: () => void;
  splitDown: () => void;
  newTerminal: () => void;
  closePane: () => void;
  focus: () => void;
};

const composerHandles = new Set<ComposerCommandHandle>();
const terminalHandles = new Set<TerminalCommandHandle>();

export function registerComposerHandle(handle: ComposerCommandHandle) {
  composerHandles.add(handle);
  return () => {
    composerHandles.delete(handle);
  };
}

export function registerTerminalHandle(handle: TerminalCommandHandle) {
  terminalHandles.add(handle);
  return () => {
    terminalHandles.delete(handle);
  };
}

function isElementVisible(el: HTMLElement | null): el is HTMLElement {
  if (!el || !el.isConnected) return false;
  if (el.closest("[hidden], [inert], [aria-hidden='true']")) return false;
  return el.getClientRects().length > 0;
}

function resolveHandle<T extends { element: () => HTMLElement | null }>(
  handles: ReadonlySet<T>,
  activePane: Pane,
  preferredTarget?: EventTarget | null,
): T | undefined {
  const focusNode =
    preferredTarget instanceof Node
      ? preferredTarget
      : document.activeElement instanceof Node
        ? document.activeElement
        : null;
  let activePaneMatch: T | undefined;
  let fallback: T | undefined;
  for (const handle of handles) {
    const el = handle.element();
    if (!isElementVisible(el)) continue;
    if (focusNode && el.contains(focusNode)) return handle;
    const paneEl = el.closest<HTMLElement>("[data-pane]");
    if (!activePaneMatch && paneEl?.dataset.pane === activePane) {
      activePaneMatch = handle;
    }
    if (!fallback) fallback = handle;
  }
  return activePaneMatch ?? fallback;
}

export function resolveComposerHandle(
  activePane: Pane,
  preferredTarget?: EventTarget | null,
): ComposerCommandHandle | undefined {
  return resolveHandle(composerHandles, activePane, preferredTarget);
}

export function resolveTerminalHandle(
  activePane: Pane,
  preferredTarget?: EventTarget | null,
): TerminalCommandHandle | undefined {
  return resolveHandle(terminalHandles, activePane, preferredTarget);
}

export function hasVisibleTerminal(): boolean {
  for (const handle of terminalHandles) {
    if (isElementVisible(handle.element())) return true;
  }
  return false;
}

const recentStorageKey = "lever:recent-commands";
const maxRecentCommands = 8;

export function readRecentCommands(): string[] {
  try {
    const raw = JSON.parse(localStorage.getItem(recentStorageKey) ?? "[]");
    if (!Array.isArray(raw)) return [];
    return raw
      .filter((item): item is string => typeof item === "string" && item.length > 0)
      .slice(0, maxRecentCommands);
  } catch {
    return [];
  }
}

export function recordRecentCommand(id: string): string[] {
  const next = [
    id,
    ...readRecentCommands().filter((item) => item !== id),
  ].slice(0, maxRecentCommands);
  try {
    localStorage.setItem(recentStorageKey, JSON.stringify(next));
  } catch {
    // Ignore storage quota or private-mode failures.
  }
  return next;
}
