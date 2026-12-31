export type SavedMessagePositionMeta = {
  anchor?: string;
  tailKey?: string;
  activitySequence?: number;
};

export type PersistedVirtualItem = {
  key: string | number;
  index: number;
  start: number;
  end: number;
  size: number;
  lane: number;
};

export type PersistedMessagePosition = {
  item: PersistedVirtualItem;
  offset: number;
  anchor?: string;
  tailKey?: string;
  activitySequence?: number;
  updatedAt?: number;
};

const MAX_PERSISTED_POSITIONS = 120;

/**
 * Creates a Map-compatible reading position store backed by `localStorage` so
 * unfinished reading positions survive tab closes and page reloads, and clear
 * automatically when the user scrolls to the bottom.
 */
export function createPersistentMessagePositions<
  T extends PersistedMessagePosition,
>(
  storageKey: string,
  storage?: Pick<Storage, "getItem" | "setItem"> | null,
): Map<string, T> {
  const backing =
    storage !== undefined
      ? storage
      : typeof globalThis !== "undefined" && "localStorage" in globalThis
        ? globalThis.localStorage
        : undefined;
  const map = new Map<string, T>();
  try {
    const raw = backing?.getItem(storageKey);
    if (raw) {
      const parsed: unknown = JSON.parse(raw);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        for (const [key, entry] of Object.entries(parsed)) {
          if (
            entry &&
            typeof entry === "object" &&
            "item" in entry &&
            entry.item &&
            typeof entry.item === "object" &&
            "key" in entry.item &&
            typeof (entry as { offset?: unknown }).offset === "number" &&
            Number.isFinite((entry as { offset: number }).offset)
          ) {
            map.set(key, entry as T);
          }
        }
      }
    }
  } catch {
    // Corrupted or unavailable storage falls back to in-memory positions.
  }

  const persistNow = () => {
    if (!backing) return;
    try {
      const entries = Array.from(map.entries());
      if (entries.length > MAX_PERSISTED_POSITIONS) {
        entries.sort(
          (a, b) => (b[1].updatedAt ?? 0) - (a[1].updatedAt ?? 0),
        );
        const kept = entries.slice(0, MAX_PERSISTED_POSITIONS);
        map.clear();
        for (const [k, v] of kept) map.set(k, v);
      }
      backing.setItem(storageKey, JSON.stringify(Object.fromEntries(map)));
    } catch {
      // Quota errors still retain in-memory scroll restoration for this window.
    }
  };

  // Coalesce browser localStorage writes off the scroll/switch frame and flush
  // synchronously on pagehide/beforeunload. Explicit storage arguments (tests)
  // persist synchronously.
  const canDefer =
    storage === undefined &&
    typeof window !== "undefined" &&
    typeof window.setTimeout === "function";
  let persistTimer: number | null = null;
  let dirty = false;
  const flush = () => {
    if (persistTimer !== null) {
      window.clearTimeout(persistTimer);
      persistTimer = null;
    }
    if (!dirty) return;
    dirty = false;
    persistNow();
  };
  if (canDefer) {
    window.addEventListener("pagehide", flush);
    window.addEventListener("beforeunload", flush);
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", () => {
        if (document.visibilityState === "hidden") flush();
      });
    }
  }
  const persist = () => {
    if (!backing) return;
    if (!canDefer) {
      persistNow();
      return;
    }
    dirty = true;
    if (persistTimer !== null) window.clearTimeout(persistTimer);
    persistTimer = window.setTimeout(flush, 150);
  };

  const baseSet = map.set.bind(map);
  const baseDelete = map.delete.bind(map);
  const baseClear = map.clear.bind(map);

  map.set = (key: string, value: T) => {
    const stamped = { ...value, updatedAt: Date.now() } as T;
    baseSet(key, stamped);
    persist();
    return map;
  };
  map.delete = (key: string) => {
    const existed = baseDelete(key);
    if (existed) persist();
    return existed;
  };
  map.clear = () => {
    if (map.size === 0) return;
    baseClear();
    persist();
  };

  return map;
}

export type TimelineVisibleSnapshot = {
  itemsSig: string;
  activitySequence: number;
  tailContentSig: string;
};

/**
 * Returns whether a saved non-bottom reading position is still valid for the
 * conversation's current activity sequence and tail item.
 *
 * A saved position becomes stale when:
 * - New completed/unread activity arrived after the position was saved
 *   (`activitySequence` advanced), even if another device already marked it read;
 * - Or a newer item was appended to the latest window (`tailKey` changed when
 *   the saved position was not anchored inside an older history window).
 */
export function isSavedMessagePositionFresh(
  saved: SavedMessagePositionMeta | undefined,
  current: {
    activitySequence?: number;
    tailKey?: string;
  },
): boolean {
  if (!saved) return false;
  const savedSeq = saved.activitySequence ?? 0;
  const currentSeq = current.activitySequence ?? 0;
  if (currentSeq > savedSeq) return false;
  if (
    !saved.anchor &&
    saved.tailKey &&
    current.tailKey &&
    saved.tailKey !== current.tailKey
  ) {
    return false;
  }
  return true;
}

/**
 * Computes whether a retained (hidden) timeline changed while inactive and
 * needs scroll restoration upon becoming active again.
 */
export function timelineChangedWhileHidden(
  lastVisible: TimelineVisibleSnapshot,
  current: TimelineVisibleSnapshot,
): boolean {
  return (
    lastVisible.itemsSig !== current.itemsSig ||
    lastVisible.activitySequence !== current.activitySequence ||
    lastVisible.tailContentSig !== current.tailContentSig
  );
}

/**
 * Computes the effective read cursor to acknowledge for an actively viewed
 * conversation, including when SSE delivered a newly settled run in place
 * before the history query's HTTP snapshot advanced `page.cursor`.
 */
export function resolveVisibleReadCursor({
  pageCursor,
  conversationUnreadSequence,
  latestRun,
}: {
  pageCursor: number | undefined;
  conversationUnreadSequence: number;
  latestRun?: { status: string; unreadSequence?: number };
}): number | undefined {
  if (pageCursor === undefined) return undefined;
  if (
    conversationUnreadSequence > pageCursor &&
    latestRun &&
    !["starting", "running", "cancelling"].includes(latestRun.status) &&
    !(latestRun.unreadSequence && latestRun.unreadSequence > 0)
  ) {
    return conversationUnreadSequence;
  }
  return pageCursor;
}

/**
 * Returns the `messagePositions` key to evict when a React Query cache entry is
 * removed. Handles both Chat (`["chat", chatId]`) and Topic runs
 * (`["session", sessionId, "runs", ...]`).
 */
export function messagePositionKeyForRemovedQuery(
  queryKey: readonly unknown[],
): string | undefined {
  if (
    queryKey[0] === "chat" &&
    queryKey.length === 2 &&
    typeof queryKey[1] === "string"
  ) {
    return queryKey[1];
  }
  if (
    queryKey[0] === "session" &&
    queryKey.length === 4 &&
    typeof queryKey[1] === "string" &&
    queryKey[2] === "runs"
  ) {
    return `topic:${queryKey[1]}`;
  }
  return undefined;
}

export type VirtualizerRowElementLike = {
  hasAttribute: (name: string) => boolean;
  getBoundingClientRect: () => { height: number };
  style: { top: string };
};

export type VirtualizerContainerLike<Row extends VirtualizerRowElementLike> = {
  children: Iterable<Row | unknown>;
  style: { height: string };
};

export type VirtualizerDomSyncTarget<
  Row extends VirtualizerRowElementLike = HTMLDivElement,
  K = string | number | bigint,
> = {
  options: {
    count: number;
    scrollMargin: number;
    getItemKey: (index: number) => K;
  };
  elementsCache: Map<K, Row>;
  itemSizeCache: Map<K, number>;
  measurementsCache: ReadonlyArray<
    { start: number; size: number } | undefined
  >;
  getVirtualItems: () => ReadonlyArray<{
    index: number;
    key: K;
    start: number;
    size: number;
  }>;
  indexFromElement: (node: Row) => number;
  measureElement: (node: Row | null) => void;
  resizeItem: (index: number, size: number) => void;
  getTotalSize: () => number;
};

function isVirtualizerRowElement<Row extends VirtualizerRowElementLike>(
  child: unknown,
): child is Row {
  return (
    typeof child === "object" &&
    child !== null &&
    "hasAttribute" in child &&
    typeof (child as VirtualizerRowElementLike).hasAttribute === "function" &&
    (child as VirtualizerRowElementLike).hasAttribute("data-index")
  );
}

/**
 * Reconciles mounted virtualizer rows and container height against actual DOM
 * geometry after visibility transitions, in-place tail growth, or downward
 * scroll attempts at the bottom. Reads all row heights before writing so a
 * mismatch never causes interleaved read/write layout thrashing.
 */
export function reconcileVirtualizerLayout<
  Row extends VirtualizerRowElementLike,
  K = string | number | bigint,
>(
  container: VirtualizerContainerLike<Row>,
  instance: VirtualizerDomSyncTarget<Row, K>,
): boolean {
  const count = instance.options.count;
  if (count <= 0) return false;

  const mounted: Array<{
    node: Row;
    index: number;
    key: K;
    measured: number;
    reattach: boolean;
    staleSize: boolean;
  }> = [];

  for (const child of container.children) {
    if (!isVirtualizerRowElement<Row>(child)) continue;
    const index = instance.indexFromElement(child);
    if (index < 0 || index >= count) continue;
    const key = instance.options.getItemKey(index);
    const measured = Math.round(child.getBoundingClientRect().height);
    if (measured <= 0) continue;
    const reattach = instance.elementsCache.get(key) !== child;
    const cached =
      instance.itemSizeCache.get(key) ??
      instance.measurementsCache[index]?.size;
    const staleSize = cached === undefined || Math.abs(measured - cached) > 1;
    mounted.push({ node: child, index, key, measured, reattach, staleSize });
  }

  let changed = false;
  // measureElement may already resize a reattached row. Let the virtualizer
  // account for every remaining delta, including scroll-anchor adjustments.
  for (const { node, index, key, measured, reattach, staleSize } of mounted) {
    if (reattach) {
      instance.measureElement(node);
      changed = true;
    }
    if (staleSize && instance.itemSizeCache.get(key) !== measured) {
      instance.resizeItem(index, measured);
      changed = true;
    }
  }

  const expectedTotal = instance.getTotalSize();
  const currentHeight = Number.parseFloat(container.style.height);
  if (
    expectedTotal > 0 &&
    (!Number.isFinite(currentHeight) ||
      Math.abs(currentHeight - expectedTotal) > 1)
  ) {
    container.style.height = `${expectedTotal}px`;
    changed = true;
  }

  const scrollMargin = instance.options.scrollMargin;
  for (const item of instance.getVirtualItems()) {
    const node = instance.elementsCache.get(item.key);
    if (!node) continue;
    const expectedTop = item.start - scrollMargin;
    const currentTop = Number.parseFloat(node.style.top);
    if (
      !Number.isFinite(currentTop) ||
      Math.abs(currentTop - expectedTop) > 1
    ) {
      node.style.top = `${expectedTop}px`;
      changed = true;
    }
  }

  return changed;
}
