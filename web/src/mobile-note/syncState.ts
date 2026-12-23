// Pure sync state helpers for the iOS mobile-note WebView editor.
// Kept framework-free so they can be verified directly by unit tests.

export const UNTITLED_NOTE_TITLE = "未命名笔记";

export function normalizeMobileNoteTitle(value: string): string {
  const trimmed = value.trim();
  return trimmed ? trimmed.slice(0, 100) : UNTITLED_NOTE_TITLE;
}

export function normalizeMobileNoteProject(value: string): string {
  return value.trim();
}

/**
 * 3-way merges note titles using Host-equivalent normalization so transient
 * trailing whitespace or blank-title placeholders (`""` vs `"未命名笔记"`)
 * never cause false conflicts.
 */
export function mergeMobileNoteTitle(
  base: string,
  local: string,
  remote: string,
): string | null {
  const nb = normalizeMobileNoteTitle(base);
  const nl = normalizeMobileNoteTitle(local);
  const nr = normalizeMobileNoteTitle(remote);
  if (nr === nb || nr === nl) return local;
  if (nl === nb) return remote;
  return null;
}

/**
 * 3-way merges note project tags using trimmed comparison.
 */
export function mergeMobileNoteProject(
  base: string,
  local: string,
  remote: string,
): string | null {
  const nb = normalizeMobileNoteProject(base);
  const nl = normalizeMobileNoteProject(local);
  const nr = normalizeMobileNoteProject(remote);
  if (nr === nb || nr === nl) return local;
  if (nl === nb) return remote;
  return null;
}

export type SaveAckAction =
  | "ignore"
  | "advance-only"
  | "apply-merged-clean"
  | "rebase-merged";

export type ClassifySaveAckInput = {
  seq?: number;
  lastAckSeq: number;
  merged?: boolean;
  dirtyContent: boolean;
  dirtyMeta: boolean;
  ackClientEditGen?: number;
  ackSessionId?: string;
  currentEditGen: number;
  currentSessionId: string;
  docMatchesSent: boolean;
  metaMatchesSent: boolean;
};

/**
 * Decides how the WebView editor should react to a `200 OK` save ACK:
 * - Unmerged ACK (`!merged`): strictly an ancestor of current local typing.
 *   Advance the synced baseline ONLY; never mutate editor state or 3-way merge.
 * - Merged ACK (`merged === true`): the Host combined concurrent remote changes
 *   into our submitted snapshot `S1`. Apply directly if no newer local typing
 *   happened during RTT, or rebase newer typing using `S1` (never `oldBase`) as base.
 */
export function classifySaveAck(input: ClassifySaveAckInput): SaveAckAction {
  const seq = input.seq ?? 0;
  if (seq > 0 && seq <= input.lastAckSeq) {
    return "ignore";
  }
  if (!input.merged) {
    return "advance-only";
  }
  const sameSessionNewer =
    Boolean(input.ackSessionId) &&
    input.ackSessionId === input.currentSessionId &&
    (input.ackClientEditGen ?? 0) > 0 &&
    (input.ackClientEditGen ?? 0) < input.currentEditGen;
  const hasNewerLocal =
    input.dirtyContent ||
    input.dirtyMeta ||
    sameSessionNewer ||
    !input.docMatchesSent ||
    !input.metaMatchesSent;
  return hasNewerLocal ? "rebase-merged" : "apply-merged-clean";
}

export type PendingRemoteUpdate = {
  version?: string;
  title?: string;
  project?: string;
  markdown: string;
  baseMarkdown?: string;
  baseTitle?: string;
  baseProject?: string;
};

/**
 * Coalesces sequential remote updates arriving while CJK IME composition is
 * active, preserving the earliest ancestor `baseMarkdown`/`baseTitle`/`baseProject`
 * while keeping the latest remote payload (`markdown`, `title`, `project`, `version`).
 */
export function coalescePendingRemoteUpdate(
  existing: PendingRemoteUpdate | null,
  incoming: PendingRemoteUpdate,
): PendingRemoteUpdate {
  if (!existing) return incoming;
  return {
    version: incoming.version ?? existing.version,
    title: incoming.title !== undefined ? incoming.title : existing.title,
    project: incoming.project !== undefined ? incoming.project : existing.project,
    markdown: incoming.markdown,
    baseMarkdown: existing.baseMarkdown ?? incoming.baseMarkdown,
    baseTitle: existing.baseTitle ?? incoming.baseTitle,
    baseProject: existing.baseProject ?? incoming.baseProject,
  };
}

export type ReconcileRemoteMetaFieldInput = {
  incoming: string | undefined;
  currentValue: string;
  lastSynced: string;
  baseValue?: string;
  dirtyMeta: boolean;
  composing: boolean;
  normalize: (value: string) => string;
};

export type ReconcileRemoteMetaFieldResult = {
  value: string;
  lastSynced: string;
  changedDom: boolean;
  deferred?: string;
};

/**
 * Keeps DOM input state and `lastSynced*Ref` strictly consistent when external
 * title/project updates arrive (including via `applyRemote`, `ackSave`, or
 * `window.leverNote.sync`):
 * - Never advances `lastSynced` while leaving DOM stale.
 * - If composing (IME), defers updating BOTH DOM and `lastSynced` until composition ends.
 * - If no uncommitted local edit exists for the field, updates BOTH DOM and
 *   `lastSynced` (even if the input is currently focused).
 */
export function reconcileRemoteMetaField(
  input: ReconcileRemoteMetaFieldInput,
): ReconcileRemoteMetaFieldResult {
  const {
    incoming,
    currentValue,
    lastSynced,
    dirtyMeta,
    composing,
    normalize,
  } = input;
  if (incoming === undefined) {
    return { value: currentValue, lastSynced, changedDom: false };
  }
  const effectiveBase = input.baseValue ?? lastSynced;
  const hasLocalFieldEdit =
    dirtyMeta || normalize(currentValue) !== normalize(effectiveBase);
  if (hasLocalFieldEdit) {
    return { value: currentValue, lastSynced, changedDom: false };
  }
  if (composing) {
    return {
      value: currentValue,
      lastSynced,
      changedDom: false,
      deferred: incoming,
    };
  }
  if (normalize(incoming) === normalize(currentValue)) {
    return { value: currentValue, lastSynced: incoming, changedDom: false };
  }
  return { value: incoming, lastSynced: incoming, changedDom: true };
}
