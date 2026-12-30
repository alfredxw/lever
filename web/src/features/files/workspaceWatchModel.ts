export interface WorkspaceChangeEvent {
  type: "workspace-changed";
  rootId?: string;
  overflow?: boolean;
  degraded?: boolean;
  dirs?: string[];
  paths?: string[];
  removed?: string[];
  gitStatus?: boolean;
  gitRefs?: boolean;
}

export const GIT_WATCH_MIN_GAP_MS = 1500;
export const FOCUS_REVALIDATE_DEBOUNCE_MS = 250;
export const REMOVED_FILE_RECHECK_MS = 300;

export interface WorkspaceChangeClassification {
  refreshDirs: string[] | "all" | null;
  refreshSearch: boolean;
  refreshGitStatus: boolean;
  refreshGitRefs: boolean;
  openFileAction: "none" | "modified" | "removed";
}

export function classifyWorkspaceChangeEvent(
  event: WorkspaceChangeEvent,
  openFile?: { rootId: string; path: string },
): WorkspaceChangeClassification {
  const overflow = Boolean(event.overflow);
  const dirs = event.dirs ?? [];
  const paths = event.paths ?? [];
  const removed = event.removed ?? [];

  let refreshDirs: string[] | "all" | null = null;
  if (overflow) {
    refreshDirs = "all";
  } else if (dirs.length > 0) {
    refreshDirs = dirs;
  }

  let openFileAction: "none" | "modified" | "removed" = "none";
  if (openFile && (!event.rootId || event.rootId === openFile.rootId)) {
    if (removed.includes(openFile.path)) {
      openFileAction = "removed";
    } else if (overflow || paths.includes(openFile.path)) {
      openFileAction = "modified";
    }
  }

  return {
    refreshDirs,
    refreshSearch:
      overflow || dirs.length > 0 || paths.length > 0 || removed.length > 0,
    refreshGitStatus:
      overflow || Boolean(event.gitStatus) || Boolean(event.gitRefs),
    refreshGitRefs: overflow || Boolean(event.gitRefs),
    openFileAction,
  };
}

export interface ThrottledAction {
  trigger: () => void;
  flushIfPending: () => void;
  cancel: () => void;
}

/**
 * Leading + trailing throttle with a minimum gap between runs. When `isPaused()`
 * returns true (for example, while the browser tab is hidden), triggers are
 * recorded as pending and flushed once `flushIfPending()` runs on reveal.
 */
export function createMinGapThrottle(
  fn: () => void,
  minGapMs: number,
  options?: {
    now?: () => number;
    isPaused?: () => boolean;
  },
): ThrottledAction {
  const nowFn = options?.now ?? (() => Date.now());
  const isPaused = options?.isPaused ?? (() => false);
  let lastRunAt = 0;
  let pending = false;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const runNow = () => {
    timer = undefined;
    if (isPaused()) {
      pending = true;
      return;
    }
    pending = false;
    lastRunAt = nowFn();
    fn();
  };

  const trigger = () => {
    if (isPaused()) {
      pending = true;
      return;
    }
    const elapsed = nowFn() - lastRunAt;
    if (lastRunAt === 0 || elapsed >= minGapMs) {
      if (timer !== undefined) {
        clearTimeout(timer);
        timer = undefined;
      }
      runNow();
      return;
    }
    pending = true;
    if (timer === undefined) {
      timer = setTimeout(runNow, minGapMs - elapsed);
    }
  };

  const flushIfPending = () => {
    if (!pending) return;
    trigger();
  };

  const cancel = () => {
    pending = false;
    if (timer !== undefined) {
      clearTimeout(timer);
      timer = undefined;
    }
  };

  return { trigger, flushIfPending, cancel };
}

// Tracks active inline rename / new-entry edits in FileTree per sourceKey so
// incoming workspace-change invalidations defer until inline editing finishes.
const editingTrees = new Map<string, number>();
const deferredTreeFlushes = new Map<string, Set<() => void>>();

export function setFileTreeEditing(sourceKey: string, editing: boolean) {
  if (!sourceKey) return;
  const prev = editingTrees.get(sourceKey) ?? 0;
  if (editing) {
    editingTrees.set(sourceKey, prev + 1);
    return;
  }
  const next = Math.max(0, prev - 1);
  if (next > 0) {
    editingTrees.set(sourceKey, next);
    return;
  }
  editingTrees.delete(sourceKey);
  const callbacks = deferredTreeFlushes.get(sourceKey);
  if (callbacks) {
    deferredTreeFlushes.delete(sourceKey);
    for (const cb of callbacks) cb();
  }
}

export function runOrDeferTreeInvalidation(sourceKey: string, fn: () => void) {
  if (!sourceKey || (editingTrees.get(sourceKey) ?? 0) === 0) {
    fn();
    return;
  }
  let set = deferredTreeFlushes.get(sourceKey);
  if (!set) {
    set = new Set();
    deferredTreeFlushes.set(sourceKey, set);
  }
  set.add(fn);
}
