import * as React from "react";
import {
  useVirtualizer,
  type VirtualItem,
  type Virtualizer,
} from "@tanstack/react-virtual";
import { ArrowDown } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import {
  isSavedMessagePositionFresh,
  reconcileVirtualizerLayout,
  timelineChangedWhileHidden,
  type TimelineVisibleSnapshot,
} from "./messageScrollerState";

export type MessagePositions = Map<
  string,
  {
    item: VirtualItem;
    offset: number;
    anchor?: string;
    tailKey?: string;
    activitySequence?: number;
  }
>;

export type ScrollAlign = "start" | "center";

export type ScrollToMessageOptions = {
  rememberPosition?: boolean;
};

type ScrollControls = {
  scrollToEnd: () => void;
  prepareReveal?: (id: string) => void;
  clearPreparedReveal?: (id: string) => void;
  scrollToMessage: (
    id: string,
    align?: ScrollAlign,
    options?: ScrollToMessageOptions,
  ) => boolean;
  getViewport: () => HTMLDivElement | null;
  scrollRangeIntoView: (range: Range, topInset?: number) => void;
};

const estimatedHeight = 260;
const rowGap = 24;
const paddingStart = 32;
const revealSettleMs = 450;
const scrollKeys = new Set([
  "ArrowUp",
  "ArrowDown",
  "PageUp",
  "PageDown",
  "Home",
  "End",
  " ",
]);

let lastMeasuredViewportRect: { width: number; height: number } | undefined;
let lastFloatingDockHeight = 0;
const lastFloatingDockHeightByKind = new Map<string, number>();
let lastManualScrollAt = 0;

export function getLastManualScrollAt() {
  return lastManualScrollAt;
}

function noteManualScroll() {
  lastManualScrollAt = performance.now();
}

const observeVisibleElementRect = (
  instance: Virtualizer<HTMLDivElement, HTMLDivElement>,
  cb: (rect: { width: number; height: number }) => void,
) => {
  const element = instance.scrollElement;
  const targetWindow = instance.targetWindow;
  if (!element || !targetWindow) return;
  const notify = (width: number, height: number) => {
    if (width <= 0 || height <= 0) return;
    const rounded = { width: Math.round(width), height: Math.ceil(height) };
    lastMeasuredViewportRect = rounded;
    cb(rounded);
  };
  if (!lastMeasuredViewportRect || !targetWindow.ResizeObserver) {
    notify(element.clientWidth, element.clientHeight);
  }
  if (!targetWindow.ResizeObserver) return;
  const observer = new targetWindow.ResizeObserver(([entry]) => {
    const width = entry?.contentRect.width ?? element.clientWidth;
    const height = entry?.contentRect.height ?? element.clientHeight;
    notify(width, height);
  });
  observer.observe(element, { box: "content-box" });
  return () => observer.unobserve(element);
};

// Defer initial row measurement to TanStack Virtual's batched ResizeObserver
// pass instead of forcing N unbatched offsetHeight reflows during React ref
// commits, and ignore 0-height reports from content-visibility: hidden panels.
const measureVisibleRowElement = (
  element: HTMLDivElement,
  entry: ResizeObserverEntry | undefined,
  instance: Virtualizer<HTMLDivElement, HTMLDivElement>,
) => {
  if (entry) {
    const blockSize = entry.borderBoxSize?.[0]?.blockSize;
    const size = Math.round(
      blockSize !== undefined ? blockSize : entry.contentRect.height,
    );
    if (size > 0) return size;
  }
  const index = instance.indexFromElement(element);
  const key = instance.options.getItemKey(index);
  const cached = instance.itemSizeCache.get(key);
  if (cached !== undefined) return cached;
  if (
    entry ||
    (instance.targetWindow ?? element.ownerDocument.defaultView)?.ResizeObserver
  ) {
    return instance.options.estimateSize(index);
  }
  return element.offsetHeight;
};

type History = {
  active?: boolean;
  historyId?: string;
  positions?: MessagePositions;
};
type HistoryStore = {
  controls: React.RefObject<ScrollControls | null>;
  getSnapshot: () => History;
  subscribe: (listener: () => void) => () => void;
};
const HistoryContext = React.createContext<HistoryStore | null>(null);

export function MessageScrollerProvider({
  active = true,
  historyId,
  positions,
  children,
}: React.PropsWithChildren<History>) {
  const controls = React.useRef<ScrollControls>(null);
  const snapshotRef = React.useRef<History>({ active, historyId, positions });
  const listenersRef = React.useRef<Set<() => void>>(new Set());
  React.useLayoutEffect(() => {
    const prev = snapshotRef.current;
    if (
      prev.active === active &&
      prev.historyId === historyId &&
      prev.positions === positions
    ) {
      return;
    }
    snapshotRef.current = { active, historyId, positions };
    for (const listener of listenersRef.current) listener();
  }, [active, historyId, positions]);
  // Keep provider value referentially constant so toggling `active` on tab
  // switches does not trigger React context propagation across memoized rows.
  const store = React.useMemo<HistoryStore>(
    () => ({
      controls,
      getSnapshot: () => snapshotRef.current,
      subscribe: (listener) => {
        listenersRef.current.add(listener);
        return () => {
          listenersRef.current.delete(listener);
        };
      },
    }),
    [],
  );
  return (
    <HistoryContext.Provider value={store}>{children}</HistoryContext.Provider>
  );
}

const emptyControls: React.RefObject<ScrollControls | null> = { current: null };

export function useMessageScroller() {
  return React.useContext(HistoryContext)?.controls ?? emptyControls;
}

export function useMessageScrollerStore() {
  return React.useContext(HistoryContext);
}

const RowContext = React.createContext<{
  id: string;
  index: number;
  measure: (node: HTMLDivElement | null) => void;
} | null>(null);

function TimelineRowContent<Item>({
  id,
  index,
  measure,
  item,
  render,
}: {
  id: string;
  index: number;
  measure: (node: HTMLDivElement | null) => void;
  item: Item;
  render: (item: Item, index: number) => React.ReactNode;
}) {
  const value = React.useMemo(
    () => ({ id, index, measure }),
    [id, index, measure],
  );
  return (
    <RowContext.Provider value={value}>
      {render(item, index)}
    </RowContext.Provider>
  );
}

// On scroll the virtualizer updates its window. Only build rows entering it
// unless the parent has supplied a new render function or item.
const TimelineRow = React.memo(TimelineRowContent) as typeof TimelineRowContent;

export function MessageScrollerItem({
  className,
  ...props
}: React.ComponentProps<"div">) {
  const { id, index, measure } = React.useContext(RowContext)!;
  return (
    <div
      {...props}
      ref={measure}
      data-index={index}
      data-message-id={id}
      className={cn("min-w-0", className)}
    />
  );
}

export function useFloatingDockHeight<T extends HTMLElement = HTMLElement>(
  measureKey?: unknown,
  syncSeq?: number | string,
  dockKind = "default",
  freezeWhileLoading = false,
) {
  const historyStore = React.useContext(HistoryContext);
  const nodeRef = React.useRef<T | null>(null);
  const [node, setNodeState] = React.useState<T | null>(null);
  const [height, setHeight] = React.useState(
    () => lastFloatingDockHeightByKind.get(dockKind) ?? lastFloatingDockHeight,
  );
  const lastSyncSeqRef = React.useRef(syncSeq);
  const setNode = React.useCallback((el: T | null) => {
    nodeRef.current = el;
    setNodeState((prev) => (prev === el ? prev : el));
  }, []);
  const applyHeight = React.useCallback(
    (raw: number) => {
      // Ignore 0-height reports from content-visibility: hidden panels so
      // retained tabs keep their bottomInset intact while inactive.
      if (raw <= 0) return;
      const next = Math.ceil(raw);
      const knownForKind = lastFloatingDockHeightByKind.get(dockKind) ?? 0;
      // While the conversation is still loading and ProseMirror hasn't mounted
      // its editor body yet, do not shrink below this dock kind's known steady
      // height (avoids a 43px shrink->grow jump on Frame 1 of cold Chats).
      if (freezeWhileLoading && knownForKind > 0 && next < knownForKind) {
        return;
      }
      lastFloatingDockHeight = next;
      lastFloatingDockHeightByKind.set(dockKind, next);
      setHeight((prev) => (prev === next ? prev : next));
    },
    [dockKind, freezeWhileLoading],
  );
  React.useLayoutEffect(() => {
    // Wait for the ref update so the editor is mounted. A restored draft can
    // be taller than the last dock of this kind, even with a warm query cache.
    if (node !== nodeRef.current) return;
    if (!node) {
      setHeight((prev) => (prev === 0 ? prev : 0));
      return;
    }
    if (!freezeWhileLoading && !node.closest('[data-visible="false"], [inert]')) {
      applyHeight(node.getBoundingClientRect().height);
    }
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver((entries) => {
      const entry = entries[0];
      if (!entry) return;
      const blockSize = entry.borderBoxSize?.[0]?.blockSize;
      applyHeight(blockSize ?? entry.contentRect.height);
    });
    observer.observe(node, { box: "border-box" });
    return () => observer.disconnect();
  }, [node, measureKey, freezeWhileLoading, applyHeight]);
  // A retained draft can be much taller than the last active composer. Keep
  // its own measured height until its ResizeObserver or this check updates it.
  React.useEffect(() => {
    if (!historyStore) return;
    let wasActive = Boolean(historyStore.getSnapshot().active);
    let frame = 0;
    const scheduleMeasure = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => {
        frame = 0;
        const current = nodeRef.current;
        if (!current || !current.isConnected) return;
        if (current.closest('[data-visible="false"], [inert]')) return;
        applyHeight(current.getBoundingClientRect().height);
      });
    };
    const unsubscribe = historyStore.subscribe(() => {
      const nextActive = Boolean(historyStore.getSnapshot().active);
      if (nextActive && !wasActive) scheduleMeasure();
      wasActive = nextActive;
    });
    return () => {
      cancelAnimationFrame(frame);
      unsubscribe();
    };
  }, [historyStore, applyHeight]);
  React.useLayoutEffect(() => {
    if (lastSyncSeqRef.current === syncSeq) return;
    lastSyncSeqRef.current = syncSeq;
    const current = nodeRef.current;
    if (!current) return;
    applyHeight(current.getBoundingClientRect().height);
  }, [syncSeq, applyHeight]);
  return [setNode, height] as const;
}

export function MessageTimeline<Item>({
  items,
  itemKey,
  messageId = itemKey,
  estimateItemSize,
  children,
  onLoadEarlier,
  historyAnchor,
  activitySequence = 0,
  tailContentSig = "",
  scrollToEndSeq = 0,
  onLoadNewer,
  loadingNewer,
  onLatest,
  onVisibleEnd,
  bottomInset = 0,
  empty,
  notice,
  overlay,
  busy,
  inert,
  className,
}: {
  items: readonly Item[];
  itemKey: (item: Item) => string;
  /** Address used by unread, search and deep links when a row's render key differs. */
  messageId?: (item: Item) => string;
  estimateItemSize?: (item: Item, index: number) => number;
  children: (item: Item, index: number) => React.ReactNode;
  onLoadEarlier?: () => void;
  historyAnchor?: string;
  activitySequence?: number;
  tailContentSig?: string;
  scrollToEndSeq?: number;
  onLoadNewer?: () => void;
  loadingNewer?: boolean;
  onLatest?: () => void;
  onVisibleEnd?: () => void;
  bottomInset?: number;
  empty?: React.ReactNode;
  notice?: React.ReactNode;
  overlay?: React.ReactNode;
  busy?: boolean;
  inert?: boolean;
  className?: string;
}) {
  const { t } = useTranslation();
  const historyStore = React.useContext(HistoryContext)!;
  const { controls } = historyStore;
  const { active, historyId, positions } = React.useSyncExternalStore(
    historyStore.subscribe,
    historyStore.getSnapshot,
    historyStore.getSnapshot,
  );
  const viewport = React.useRef<HTMLDivElement>(null);
  const tailKey =
    items.length > 0 ? itemKey(items[items.length - 1]) : undefined;
  const [initial] = React.useState(() => {
    if (!historyId) return undefined;
    const saved = positions?.get(historyId);
    if (!isSavedMessagePositionFresh(saved, { activitySequence, tailKey })) {
      if (saved) positions?.delete(historyId);
      return undefined;
    }
    return saved;
  });
  const [atEnd, setAtEnd] = React.useState(!initial);
  const [resumedSaved, setResumedSaved] = React.useState(Boolean(initial));
  // Observe the rendered end, not the virtualizer's estimated height. A
  // retained panel, a prefetched page or a jump into history is not a read.
  React.useEffect(() => {
    const node = viewport.current;
    if (!onVisibleEnd || !active || inert || onLoadNewer || !node) return;
    let frame = 0;
    const check = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => {
        if (!node.clientHeight || node.closest('[data-visible="false"], [inert]')) return;
        if (node.scrollHeight - node.clientHeight - node.scrollTop <= 2) onVisibleEnd();
      });
    };
    const observer = new ResizeObserver(check);
    observer.observe(node);
    if (node.firstElementChild) observer.observe(node.firstElementChild);
    node.addEventListener("scroll", check, { passive: true });
    check();
    return () => {
      cancelAnimationFrame(frame);
      node.removeEventListener("scroll", check);
      observer.disconnect();
    };
  }, [active, inert, onLoadNewer, onVisibleEnd, tailKey]);
  const atEndRef = React.useRef(!initial);
  const stickingToEndRef = React.useRef(!initial);
  const programmaticPositionRef = React.useRef(false);
  const rememberProgrammaticRef = React.useRef(false);
  const lastScrollMetricsRef = React.useRef<{
    top: number;
    height: number;
  } | null>(null);
  const lastViewportRectRef = React.useRef<{
    width: number;
    height: number;
  } | null>(null);
  const bottomInsetRef = React.useRef(bottomInset);
  bottomInsetRef.current = bottomInset;
  const prevBottomInsetRef = React.useRef(bottomInset);
  const requestedAtStart = React.useRef(false);
  const activeRef = React.useRef(active);
  activeRef.current = active;
  const itemsRef = React.useRef(items);
  itemsRef.current = items;
  const messageIdRef = React.useRef(messageId);
  messageIdRef.current = messageId;
  const windowRef = React.useRef({ anchor: historyAnchor, hasNewer: !!onLoadNewer });
  windowRef.current = { anchor: historyAnchor, hasNewer: !!onLoadNewer };
  const pendingReveal = React.useRef<{
    id: string;
    index: number;
    align: ScrollAlign;
    until: number;
  } | null>(null);
  const preparedRevealRef = React.useRef<string | null>(null);
  const realignFrame = React.useRef<number | null>(null);
  const endCheckFrame = React.useRef<number | null>(null);
  const reconcileFrameRef = React.useRef<number | null>(null);
  const reconcileKeepAtEndRef = React.useRef(false);
  const reconcileOnlyAtEndRef = React.useRef(false);
  const lastTotalSize = React.useRef(0);
  const lastWrittenScrollTop = React.useRef<number | null>(null);
  const lastObservedScrollTopRef = React.useRef<number | null>(null);
  const retainedRows = React.useRef<VirtualItem[]>([]);
  const initializedRef = React.useRef(false);
  const wasActiveRef = React.useRef(false);
  const lastHistoryIdRef = React.useRef<string | undefined>(historyId);
  const lastKnownActivitySeqRef = React.useRef<{
    historyId?: string;
    seq: number;
  }>({ historyId, seq: activitySequence });
  if (lastKnownActivitySeqRef.current.historyId !== historyId) {
    lastKnownActivitySeqRef.current = { historyId, seq: activitySequence };
  } else if (activitySequence > lastKnownActivitySeqRef.current.seq) {
    lastKnownActivitySeqRef.current.seq = activitySequence;
  }
  // Hidden retained panels may receive `activitySequence = 0` one render before
  // `MessageScrollerProvider` flips `active` to false; retain the last known
  // positive sequence for this historyId so deactivation never stamps a stale 0.
  const resolvedActivitySequence =
    activitySequence > 0
      ? activitySequence
      : lastKnownActivitySeqRef.current.seq;
  const prevTailKeyRef = React.useRef<string | undefined>(tailKey);
  const itemsSig =
    items.length === 0 ? "0" : `${items.length}:${itemKey(items[0])}:${tailKey}`;
  const currentStateRef = React.useRef<
    TimelineVisibleSnapshot & { tailKey?: string }
  >({
    itemsSig,
    activitySequence: resolvedActivitySequence,
    tailContentSig,
    tailKey,
  });
  currentStateRef.current = {
    itemsSig,
    activitySequence: resolvedActivitySequence,
    tailContentSig,
    tailKey,
  };
  const lastVisibleStateRef = React.useRef<TimelineVisibleSnapshot | null>(
    null,
  );
  const listRef = React.useRef<ReturnType<
    typeof useVirtualizer<HTMLDivElement, HTMLDivElement>
  > | null>(null);
  const itemIndex = React.useCallback(
    (id: string) =>
      itemsRef.current.findIndex((item) => messageIdRef.current(item) === id),
    [],
  );
  const recordScrollPosition = React.useCallback(
    (top: number, end: boolean, allowInactive = false, preferredIndex?: number) => {
      if (!allowInactive && !activeRef.current) return;
      const instance = listRef.current;
      if (!instance) return;
      atEndRef.current = end;
      setAtEnd(end);
      if (end) setResumedSaved(false);
      if (!historyId || !positions) return;
      const item =
        (preferredIndex !== undefined
          ? instance.measurementsCache[preferredIndex]
          : undefined) ??
        instance.getVirtualItemForOffset(top) ??
        instance.getVirtualItemForOffset(top + paddingStart) ??
        instance.getVirtualItems()[0];
      if (end && !windowRef.current.hasNewer) positions.delete(historyId);
      else if (item) {
        positions.set(historyId, {
          item,
          offset: Math.max(0, top - item.start),
          anchor: windowRef.current.anchor,
          tailKey: currentStateRef.current.tailKey,
          activitySequence: currentStateRef.current.activitySequence,
        });
      }
    },
    [historyId, positions],
  );
  const recordScrollPositionRef = React.useRef(recordScrollPosition);
  recordScrollPositionRef.current = recordScrollPosition;
  const syncScrollPosition = React.useCallback(
    (element: HTMLDivElement | null) => {
      if (!activeRef.current || !element || !element.clientHeight) return;
      const top = element.scrollTop;
      const end = element.scrollHeight - element.clientHeight - top <= 2;
      recordScrollPosition(top, end);
    },
    [recordScrollPosition],
  );
  const scrollToEndNow = React.useCallback(
    (behavior: "auto" | "instant" | "smooth" = "instant") => {
      const instance = listRef.current;
      if (!instance) return;
      programmaticPositionRef.current = false;
      rememberProgrammaticRef.current = false;
      lastWrittenScrollTop.current = null;
      stickingToEndRef.current = true;
      setResumedSaved(false);
      if (historyId && !windowRef.current.hasNewer) positions?.delete(historyId);
      instance.scrollToEnd({ behavior });
      lastScrollMetricsRef.current = {
        top: instance.scrollOffset ?? 0,
        height: instance.getTotalSize(),
      };
      atEndRef.current = true;
      setAtEnd(true);
    },
    [historyId, positions],
  );
  const scrollToEndNowRef = React.useRef(scrollToEndNow);
  scrollToEndNowRef.current = scrollToEndNow;
  const scrollToTarget = React.useCallback(
    (index: number, align: ScrollAlign) => {
      const instance = listRef.current;
      if (!instance) return;
      // If the last unread reply fits above the dock, let its top margin
      // shrink instead of leaving a few pixels and a misleading Latest button.
      const fitsAtEnd =
        align === "start" &&
        rememberProgrammaticRef.current &&
        !windowRef.current.hasNewer &&
        index === instance.options.count - 1 &&
        (instance.measurementsCache[index]?.size ?? Infinity) +
          instance.options.paddingEnd <= (instance.scrollRect?.height ?? 0);
      if (fitsAtEnd) {
        instance.scrollToEnd({ behavior: "instant" });
      } else if (align === "start" && index === 0) {
        instance.scrollToOffset(0, { behavior: "instant" });
      } else {
        instance.scrollToIndex(index, { align, behavior: "instant" });
      }
      // The native scroll listener may have captured the pre-reveal position
      // before React processes that same event. It is no longer a user scroll.
      lastObservedScrollTopRef.current = null;
      const element = viewport.current;
      lastWrittenScrollTop.current = element?.scrollTop ?? null;
      if (activeRef.current && element && element.clientHeight) {
        lastScrollMetricsRef.current = {
          top: element.scrollTop,
          height: element.scrollHeight,
        };
        const end =
          element.scrollHeight - element.clientHeight - element.scrollTop <= 2;
        atEndRef.current = end;
        setAtEnd(end);
        if (rememberProgrammaticRef.current) {
          recordScrollPositionRef.current(element.scrollTop, end, false, index);
        }
      }
    },
    [],
  );
  const clearPendingReveal = React.useCallback(() => {
    pendingReveal.current = null;
    if (!programmaticPositionRef.current) {
      lastWrittenScrollTop.current = null;
    }
    if (realignFrame.current !== null) {
      cancelAnimationFrame(realignFrame.current);
      realignFrame.current = null;
    }
  }, []);
  const cancelEndCheck = React.useCallback(() => {
    if (endCheckFrame.current !== null) {
      cancelAnimationFrame(endCheckFrame.current);
      endCheckFrame.current = null;
    }
  }, []);
  const markManualInteraction = React.useCallback(() => {
    noteManualScroll();
    // A wheel event can precede both the first paint and its scroll event.
    // An outstanding end correction must not undo that gesture.
    cancelEndCheck();
    listRef.current?.cancelScroll();
    if (listRef.current?.options.overscan === 0) setOverscan(1);
    programmaticPositionRef.current = false;
    rememberProgrammaticRef.current = false;
    stickingToEndRef.current = false;
    lastWrittenScrollTop.current = null;
    clearPendingReveal();
  }, [cancelEndCheck, clearPendingReveal]);
  const scheduleRealign = React.useCallback(() => {
    if (realignFrame.current !== null) return;
    realignFrame.current = requestAnimationFrame(() => {
      realignFrame.current = null;
      const pending = pendingReveal.current;
      if (!activeRef.current || !pending) return;
      if (performance.now() > pending.until) {
        if (!requestedAtStart.current) pendingReveal.current = null;
        return;
      }
      const index = itemIndex(pending.id);
      if (index < 0) {
        pendingReveal.current = null;
        return;
      }
      pending.index = index;
      scrollToTarget(index, pending.align);
    });
  }, [itemIndex, scrollToTarget]);
  const scheduleRealignRef = React.useRef(scheduleRealign);
  scheduleRealignRef.current = scheduleRealign;
  const cancelReconcileMountedRows = React.useCallback(() => {
    if (reconcileFrameRef.current !== null) {
      cancelAnimationFrame(reconcileFrameRef.current);
      reconcileFrameRef.current = null;
    }
    reconcileKeepAtEndRef.current = false;
    reconcileOnlyAtEndRef.current = false;
  }, []);
  const reconcileMountedRows = React.useCallback((keepAtEnd: boolean) => {
    if (!activeRef.current) return false;
    const el = viewport.current;
    const instance = listRef.current;
    if (!el || !instance || el.clientHeight <= 0) return false;
    if (el.closest('[data-visible="false"], [inert]')) return false;
    const container = el.firstElementChild;
    if (!(container instanceof HTMLElement)) return false;
    const wasAtEnd = atEndRef.current;
    const changed = reconcileVirtualizerLayout(container, instance);
    if (!changed) return false;
    const distance = el.scrollHeight - el.clientHeight - el.scrollTop;
    if (
      keepAtEnd &&
      wasAtEnd &&
      !programmaticPositionRef.current &&
      !pendingReveal.current &&
      !preparedRevealRef.current &&
      !windowRef.current.hasNewer
    ) {
      if (distance > 2) {
        scrollToEndNowRef.current("instant");
      }
    } else if (distance > 2 && atEndRef.current) {
      atEndRef.current = false;
      setAtEnd(false);
    }
    return true;
  }, []);
  const scheduleReconcileMountedRows = React.useCallback(
    (keepAtEnd: boolean, onlyAtPhysicalEnd = false) => {
      if (keepAtEnd) reconcileKeepAtEndRef.current = true;
      if (!onlyAtPhysicalEnd) {
        reconcileOnlyAtEndRef.current = false;
      } else if (reconcileFrameRef.current === null) {
        reconcileOnlyAtEndRef.current = true;
      }
      if (reconcileFrameRef.current !== null) return;
      reconcileFrameRef.current = requestAnimationFrame(() => {
        reconcileFrameRef.current = null;
        const shouldKeepAtEnd = reconcileKeepAtEndRef.current;
        const onlyAtEnd = reconcileOnlyAtEndRef.current;
        reconcileKeepAtEndRef.current = false;
        reconcileOnlyAtEndRef.current = false;
        if (onlyAtEnd) {
          const el = viewport.current;
          if (
            !el ||
            el.clientHeight <= 0 ||
            el.scrollHeight - el.clientHeight - el.scrollTop > 4
          ) {
            return;
          }
        }
        reconcileMountedRows(shouldKeepAtEnd);
      });
    },
    [reconcileMountedRows],
  );
  const observeViewportRect = React.useCallback(
    (
      instance: Virtualizer<HTMLDivElement, HTMLDivElement>,
      cb: (rect: { width: number; height: number }) => void,
    ) =>
      observeVisibleElementRect(instance, (rect) => {
        const prev = lastViewportRectRef.current;
        lastViewportRectRef.current = rect;
        const resized =
          prev !== null &&
          (prev.width !== rect.width || prev.height !== rect.height);
        const shouldStickToEnd =
          resized &&
          activeRef.current &&
          atEndRef.current &&
          !pendingReveal.current &&
          !windowRef.current.hasNewer;
        cb(rect);
        if (shouldStickToEnd) {
          scrollToEndNowRef.current("instant");
        } else if (resized && activeRef.current && pendingReveal.current) {
          scheduleRealignRef.current();
        }
      }),
    [],
  );
  const getItemKey = React.useCallback(
    (index: number) => itemKey(items[index]),
    [items, itemKey],
  );
  const estimateItemSizeRef = React.useRef(estimateItemSize);
  estimateItemSizeRef.current = estimateItemSize;
  const estimateSize = React.useCallback((index: number) => {
    const item = itemsRef.current[index];
    if (item !== undefined && estimateItemSizeRef.current) {
      return estimateItemSizeRef.current(item, index);
    }
    return estimatedHeight;
  }, []);
  // When the last turn alone fills more than a screen, parsing another
  // Markdown reply above it can double the work before the first paint.
  // Keep the normal buffer for saved positions, jumps and smaller replies.
  const [overscan, setOverscan] = React.useState(() =>
    !initial &&
    !historyAnchor &&
    !onLoadNewer &&
    items.length > 3 &&
    lastMeasuredViewportRect &&
    estimateSize(items.length - 1) >=
      lastMeasuredViewportRect.height + estimatedHeight
      ? 0
      : 1,
  );
  React.useEffect(() => {
    if (!active || overscan >= 2 || items.length <= 3) return;
    const win = window as Window & {
      requestIdleCallback?: (
        cb: () => void,
        opts?: { timeout: number },
      ) => number;
      cancelIdleCallback?: (id: number) => void;
    };
    if (typeof win.requestIdleCallback === "function") {
      const id = win.requestIdleCallback(() => setOverscan(2), { timeout: 180 });
      return () => win.cancelIdleCallback?.(id);
    }
    const timer = window.setTimeout(() => setOverscan(2), 120);
    return () => window.clearTimeout(timer);
  }, [active, overscan, items.length]);
  const observeViewportOffset = React.useCallback(
    (
      instance: Virtualizer<HTMLDivElement, HTMLDivElement>,
      cb: (offset: number, isScrolling: boolean) => void,
    ) => {
      const element = instance.scrollElement;
      const targetWindow = instance.targetWindow;
      if (!element || !targetWindow) return;
      const useScrollend =
        instance.options.useScrollendEvent !== false &&
        "onscrollend" in targetWindow;
      let timer: number | null = null;
      let lastTop = 0;
      const onScroll = () => {
        if (!activeRef.current) return;
        const top = element.scrollTop;
        lastTop = top;
        lastObservedScrollTopRef.current = top;
        cb(top, true);
        if (!useScrollend) {
          if (timer !== null) targetWindow.clearTimeout(timer);
          timer = targetWindow.setTimeout(() => {
            timer = null;
            if (!activeRef.current) return;
            cb(lastTop, false);
          }, instance.options.isScrollingResetDelay);
        }
      };
      const onScrollEnd = () => {
        if (!activeRef.current) return;
        const top = element.scrollTop;
        lastTop = top;
        lastObservedScrollTopRef.current = top;
        cb(top, false);
      };
      element.addEventListener("scroll", onScroll, { passive: true });
      if (useScrollend) {
        element.addEventListener("scrollend", onScrollEnd, { passive: true });
      }
      return () => {
        element.removeEventListener("scroll", onScroll);
        if (useScrollend) {
          element.removeEventListener("scrollend", onScrollEnd);
        }
        if (timer !== null) targetWindow.clearTimeout(timer);
      };
    },
    [],
  );
  const getScrollElement = React.useCallback(() => viewport.current, []);
  const pendingMeasureTailKeyRef = React.useRef<string | null>(null);
  const paddingEnd = onLoadNewer ? 12 : (bottomInset > 0 ? 20 : 24) + bottomInset;
  const list = useVirtualizer<HTMLDivElement, HTMLDivElement>({
    count: items.length,
    getItemKey,
    getScrollElement,
    observeElementRect: observeViewportRect,
    observeElementOffset: observeViewportOffset,
    measureElement: measureVisibleRowElement,
    estimateSize,
    initialRect: lastMeasuredViewportRect,
    paddingStart,
    paddingEnd,
    scrollPaddingStart: rowGap,
    scrollPaddingEnd: rowGap + bottomInset,
    gap: rowGap,
    overscan,
    // directDomUpdates positions rows synchronously without blocking scroll
    // events with React flushSync commits, eliminating >50ms scroll long tasks
    // while overscan keeps upcoming rows mounted ahead of the viewport.
    useFlushSync: false,
    anchorTo: active ? "end" : "start",
    followOnAppend: Boolean(active),
    scrollEndThreshold: 2,
    directDomUpdates: true,
    directDomUpdatesMode: "position",
    initialOffset: () => {
      const viewportHeight =
        viewport.current?.clientHeight || lastMeasuredViewportRect?.height || 0;
      if (initial) {
        if (initial.item.index === 0 && initial.offset === 0) return 0;
        let sum = paddingStart;
        for (let i = 0; i < initial.item.index && i < items.length; i++) {
          sum += estimateSize(i) + rowGap;
        }
        return Math.max(0, sum + initial.offset);
      }
      let total = paddingStart + paddingEnd;
      for (let i = 0; i < items.length; i++) {
        total += estimateSize(i) + (i > 0 ? rowGap : 0);
      }
      return Math.max(0, total - viewportHeight);
    },
    initialMeasurementsCache: initial && [initial.item],
    onChange: (instance) => {
      if (!active || !instance.scrollRect?.height) return;
      const end =
        instance.getTotalSize() -
          instance.scrollRect.height -
          (instance.scrollOffset ?? 0) <=
        2;
      if (
        !stickingToEndRef.current &&
        bottomInsetRef.current === prevBottomInsetRef.current
      ) {
        atEndRef.current = end;
        setAtEnd(end);
        if (
          end &&
          initializedRef.current &&
          lastHistoryIdRef.current === historyId &&
          itemsRef.current.length > 0 &&
          historyId &&
          !windowRef.current.hasNewer
        ) {
          positions?.delete(historyId);
          setResumedSaved(false);
        }
        if (rememberProgrammaticRef.current && !end) {
          recordScrollPositionRef.current(
            instance.scrollOffset ?? 0,
            false,
            false,
            pendingReveal.current?.index,
          );
        }
      }
      const size = instance.getTotalSize();
      if (size !== lastTotalSize.current) {
        lastTotalSize.current = size;
        if (pendingReveal.current) scheduleRealign();
      }
    },
  });
  // Keep the default first-measure correction. A remounted row (e.g. a
  // collapsed notice) can also change height while scrolling up. Compensate
  // only if it was entirely above the viewport, never for a visible reply.
  list.shouldAdjustScrollPositionOnItemSizeChange = (item, _delta, instance) => {
    const top = instance.scrollOffset ?? 0;
    return instance.itemSizeCache.has(item.key)
      ? item.end <= top
      : item.start < top;
  };
  listRef.current = list;
  React.useImperativeHandle(controls, () => ({
    scrollToEnd: () => {
      preparedRevealRef.current = null;
      clearPendingReveal();
      scrollToEndNow("auto");
    },
    prepareReveal: (id) => {
      preparedRevealRef.current = id;
    },
    clearPreparedReveal: (id) => {
      if (preparedRevealRef.current === id) preparedRevealRef.current = null;
    },
    scrollToMessage: (id, align = "center", options) => {
      preparedRevealRef.current = null;
      const index = itemIndex(id);
      if (index < 0) return false;
      const remember = Boolean(options?.rememberPosition);
      programmaticPositionRef.current = true;
      rememberProgrammaticRef.current = remember;
      stickingToEndRef.current = false;
      setResumedSaved(false);
      if (historyId && !remember) positions?.delete(historyId);
      pendingReveal.current = {
        id,
        index,
        align,
        until: performance.now() + revealSettleMs,
      };
      lastTotalSize.current = list.getTotalSize();
      scrollToTarget(index, align);
      return true;
    },
    getViewport: () => viewport.current,
    scrollRangeIntoView: (range, topInset = 64) => {
      const scrollNow = () => {
        const node = viewport.current;
        if (!node || !range.startContainer.isConnected) return;
        const rects = range.getClientRects();
        const rect = rects[0] ?? range.getBoundingClientRect();
        if (!rect || (!rect.width && !rect.height)) return;
        const box = node.getBoundingClientRect();
        const visibleBottomInset = 28 + bottomInsetRef.current;
        const visibleTop = box.top + topInset;
        const visibleBottom = box.bottom - visibleBottomInset;
        if (rect.top < visibleTop || rect.bottom > visibleBottom) {
          markManualInteraction();
          const usableHeight = Math.max(40, visibleBottom - visibleTop);
          const targetTop = visibleTop + usableHeight * 0.4;
          const delta = rect.top + rect.height / 2 - targetTop;
          const nextTop = Math.max(
            0,
            Math.min(
              node.scrollHeight - node.clientHeight,
              node.scrollTop + delta,
            ),
          );
          node.scrollTop = nextTop;
          syncScrollPosition(node);
        }
        let container: Node | null = range.startContainer;
        if (container.nodeType === Node.TEXT_NODE)
          container = container.parentElement;
        while (container instanceof HTMLElement && container !== node) {
          if (container.scrollWidth > container.clientWidth + 1) {
            const style = getComputedStyle(container);
            if (style.overflowX === "auto" || style.overflowX === "scroll") {
              const cBox = container.getBoundingClientRect();
              if (rect.left < cBox.left + 16 || rect.right > cBox.right - 16) {
                const deltaX =
                  rect.left + rect.width / 2 - (cBox.left + cBox.width / 2);
                container.scrollLeft = Math.max(
                  0,
                  Math.min(
                    container.scrollWidth - container.clientWidth,
                    container.scrollLeft + deltaX,
                  ),
                );
              }
              break;
            }
          }
          container = container.parentElement;
        }
      };

      const startEl =
        range.startContainer.nodeType === Node.ELEMENT_NODE
          ? (range.startContainer as Element)
          : range.startContainer.parentElement;
      const collapsed = startEl?.closest<HTMLElement>(
        '[data-user-message-collapsed="true"]',
      );
      if (collapsed) {
        const rects = range.getClientRects();
        const rect = rects[0] ?? range.getBoundingClientRect();
        const clipBox = collapsed.getBoundingClientRect();
        if (!rect || rect.bottom > clipBox.bottom - 52) {
          collapsed.dispatchEvent(new CustomEvent("lever:expand-user-message"));
          requestAnimationFrame(scrollNow);
          return;
        }
      }
      scrollNow();
    },
  }));

  React.useLayoutEffect(() => {
    if (!active) {
      // Preserve unfinished reading position before leaving this panel using
      // cached JS scroll metrics (never DOM clientHeight/scrollHeight reads,
      // which would force a synchronous layout of the newly visible incoming
      // panel right after React toggles content-visibility).
      if (
        wasActiveRef.current &&
        !atEndRef.current &&
        !stickingToEndRef.current &&
        (!programmaticPositionRef.current || rememberProgrammaticRef.current)
      ) {
        const clientHeight =
          list.scrollRect?.height ?? lastViewportRectRef.current?.height ?? 0;
        const top =
          lastObservedScrollTopRef.current ??
          lastWrittenScrollTop.current ??
          list.scrollOffset ??
          lastScrollMetricsRef.current?.top;
        const totalHeight =
          lastScrollMetricsRef.current?.height ?? list.getTotalSize();
        if (top !== null && top !== undefined && clientHeight > 0) {
          const end = totalHeight - clientHeight - top <= 2;
          recordScrollPositionRef.current(top, end, true);
        }
      }
      wasActiveRef.current = false;
      preparedRevealRef.current = null;
      list.cancelScroll();
      clearPendingReveal();
      cancelReconcileMountedRows();
      return;
    }
    const current = currentStateRef.current;
    const reactivating = !wasActiveRef.current;
    const historyChanged = lastHistoryIdRef.current !== historyId;
    const changedWhileHidden =
      reactivating &&
      lastVisibleStateRef.current !== null &&
      timelineChangedWhileHidden(lastVisibleStateRef.current, current);
    const pending = pendingReveal.current;
    if (pending && performance.now() <= pending.until) {
      const index = itemIndex(pending.id);
      if (index >= 0) {
        pending.index = index;
        initializedRef.current = true;
        wasActiveRef.current = true;
        lastHistoryIdRef.current = historyId;
        prevTailKeyRef.current = current.tailKey;
        lastVisibleStateRef.current = {
          itemsSig: current.itemsSig,
          activitySequence: current.activitySequence,
          tailContentSig: current.tailContentSig,
        };
        scrollToTarget(index, pending.align);
        return;
      }
    }
    clearPendingReveal();
    let saved = historyId ? positions?.get(historyId) : undefined;
    let staleSavedCleared = false;
    if (saved && !isSavedMessagePositionFresh(saved, current)) {
      if (historyId) positions?.delete(historyId);
      saved = undefined;
      staleSavedCleared = true;
    }
    const leftOnProgrammaticJump =
      reactivating &&
      programmaticPositionRef.current &&
      !rememberProgrammaticRef.current;
    const initialMountAtEnd =
      !initializedRef.current &&
      !saved &&
      itemsRef.current.length > 0 &&
      !windowRef.current.hasNewer;
    // Do not compare this panel's rect against the shared module-level
    // `lastMeasuredViewportRect`: in split-pane layouts, sibling panes (e.g.
    // All Sessions with ChatActiveStrip vs a single-session pane) have
    // different heights and would falsely trigger synchronous scroll-to-end
    // reflows on every revisit. Actual resizes while hidden are handled by
    // this panel's own ResizeObserver and the passive post-layout rAF check.
    const needsRestore =
      (!initializedRef.current && !initialMountAtEnd) ||
      historyChanged ||
      changedWhileHidden ||
      staleSavedCleared;
    initializedRef.current = true;
    wasActiveRef.current = true;
    lastHistoryIdRef.current = historyId;
    prevTailKeyRef.current = current.tailKey;
    lastVisibleStateRef.current = {
      itemsSig: current.itemsSig,
      activitySequence: current.activitySequence,
      tailContentSig: current.tailContentSig,
    };
    if (!needsRestore) {
      if (reactivating && saved && !atEndRef.current) {
        programmaticPositionRef.current = false;
        rememberProgrammaticRef.current = false;
        lastWrittenScrollTop.current = null;
        setResumedSaved(true);
      } else if (
        reactivating &&
        saved &&
        atEndRef.current &&
        historyId &&
        !windowRef.current.hasNewer
      ) {
        positions?.delete(historyId);
        saved = undefined;
      }
      if (
        initialMountAtEnd &&
        !saved &&
        !pendingReveal.current &&
        !preparedRevealRef.current
      ) {
        // Measure the initially mounted rows and real viewport height in
        // ONE batched layout pass before Frame 1 paints, then write scrollTop
        // directly from the reconciled JS totalSize instead of calling
        // scrollToEndNow (which forces a second synchronous layout via
        // _elementMaxScrollOffset).
        const el = viewport.current;
        const container = el?.firstElementChild;
        if (
          el &&
          container instanceof HTMLElement &&
          !el.closest('[data-visible="false"], [inert]')
        ) {
          const width = Math.round(el.clientWidth);
          const height = Math.ceil(el.clientHeight);
          if (height > 0) {
            const rect = { width, height };
            const rectChanged =
              !list.scrollRect ||
              list.scrollRect.width !== rect.width ||
              list.scrollRect.height !== rect.height;
            lastViewportRectRef.current = rect;
            lastMeasuredViewportRect = rect;
            if (rectChanged) {
              list.scrollRect = rect;
            }
            reconcileVirtualizerLayout(container, list);
            // The estimate can include folded content. Fill the viewport now
            // if the real tail is shorter, before uncovering the new panel.
            if (
              list.options.overscan === 0 &&
              (list.measurementsCache[itemsRef.current.length - 1]?.size ?? 0) <
                height + estimatedHeight
            ) {
              setOverscan(1);
            }
            const totalSize = list.getTotalSize();
            const targetTop = Math.max(0, totalSize - height);
            el.scrollTop = targetTop;
            list.scrollOffset = targetTop;
            lastWrittenScrollTop.current = targetTop;
            lastScrollMetricsRef.current = { top: targetTop, height: totalSize };
            atEndRef.current = true;
            stickingToEndRef.current = false;
          }
        }
      } else if (
        reactivating &&
        leftOnProgrammaticJump &&
        !saved &&
        !windowRef.current.hasNewer
      ) {
        programmaticPositionRef.current = false;
        rememberProgrammaticRef.current = false;
        lastWrittenScrollTop.current = null;
        scrollToEndNow("instant");
      }
      // A draft can resize just before deactivation cancels the pending scroll.
      // Repair a missed end adjustment before paint, without measuring warm
      // panels that already match their cached viewport.
      if (
        reactivating &&
        !initialMountAtEnd &&
        !saved &&
        atEndRef.current &&
        !leftOnProgrammaticJump &&
        !pendingReveal.current &&
        !preparedRevealRef.current &&
        !windowRef.current.hasNewer &&
        list.scrollRect?.height &&
        list.getTotalSize() - list.scrollRect.height - (list.scrollOffset ?? 0) > 2
      ) {
        scrollToEndNow("instant");
      }
      // Passive post-layout safety net in case async media/fonts or a hidden
      // resize altered row heights.
      if (
        (initialMountAtEnd || reactivating) &&
        !saved &&
        (atEndRef.current || leftOnProgrammaticJump) &&
        !windowRef.current.hasNewer
      ) {
        endCheckFrame.current = requestAnimationFrame(() => {
          endCheckFrame.current = null;
          const el = viewport.current;
          if (!activeRef.current || !el || el.clientHeight <= 0) {
            return;
          }
          if (
            !atEndRef.current ||
            pendingReveal.current ||
            preparedRevealRef.current
          ) {
            return;
          }
          const changed = reconcileMountedRows(true);
          if (
            changed ||
            el.scrollHeight - el.clientHeight - el.scrollTop > 2
          ) {
            scrollToEndNowRef.current("instant");
          } else {
            stickingToEndRef.current = false;
            lastScrollMetricsRef.current = {
              top: el.scrollTop,
              height: el.scrollHeight,
            };
          }
        });
        return cancelEndCheck;
      }
      if (reactivating) {
        scheduleReconcileMountedRows(
          atEndRef.current && !windowRef.current.hasNewer,
        );
      }
      return;
    }
    const anchor =
      saved &&
      list.measurementsCache.find((item) => item.key === saved.item.key);
    // Saved positions use the virtualizer's stable key, including pending sends.
    const savedIndex =
      saved && !anchor
        ? itemsRef.current.findIndex((_, i) => list.options.getItemKey(i) === saved.item.key)
        : -1;
    if (saved && (anchor || savedIndex >= 0)) {
      programmaticPositionRef.current = false;
      rememberProgrammaticRef.current = false;
      stickingToEndRef.current = false;
      if (anchor) {
        const targetOffset =
          anchor.index === 0 && saved.offset === 0
            ? 0
            : anchor.start + saved.offset;
        list.scrollToOffset(targetOffset);
      } else {
        list.scrollToIndex(savedIndex, { align: "start", behavior: "instant" });
        if (saved.offset > 0) {
          const extraOffset = saved.offset;
          requestAnimationFrame(() => {
            const el = viewport.current;
            if (!el || !activeRef.current || stickingToEndRef.current) return;
            el.scrollTop = Math.min(
              Math.max(0, el.scrollHeight - el.clientHeight),
              el.scrollTop + extraOffset,
            );
          });
        }
      }
      atEndRef.current = false;
      setAtEnd(false);
      setResumedSaved(true);
      scheduleReconcileMountedRows(false);
    } else {
      reconcileMountedRows(true);
      scrollToEndNow("instant");
      scheduleReconcileMountedRows(true);
    }
  }, [
    active,
    historyId,
    positions,
    list,
    itemIndex,
    clearPendingReveal,
    cancelEndCheck,
    cancelReconcileMountedRows,
    reconcileMountedRows,
    scheduleReconcileMountedRows,
    scrollToTarget,
    scrollToEndNow,
  ]);

  const lastScrollToEndSeqRef = React.useRef(scrollToEndSeq);
  React.useLayoutEffect(() => {
    const requestedScrollToEnd =
      lastScrollToEndSeqRef.current !== scrollToEndSeq;
    lastScrollToEndSeqRef.current = scrollToEndSeq;
    const prevTail = prevTailKeyRef.current;
    prevTailKeyRef.current = tailKey;
    if (!active || windowRef.current.hasNewer) {
      pendingMeasureTailKeyRef.current = null;
      return;
    }
    const sent = requestedScrollToEnd && scrollToEndSeq > 0;
    if (sent) {
      preparedRevealRef.current = null;
      clearPendingReveal();
    }
    if (!sent && (!atEndRef.current || pendingReveal.current)) {
      pendingMeasureTailKeyRef.current = null;
      return;
    }
    // A scroll in progress can defer the virtualizer's ref measurement. Size
    // the newly mounted tail before paint so it never jumps from its estimate.
    const appended = tailKey && tailKey !== prevTail && (sent || prevTail);
    if (tailKey !== prevTail) {
      pendingMeasureTailKeyRef.current = appended ? tailKey : null;
    }
    const pending = pendingMeasureTailKeyRef.current;
    const row = pending ? list.elementsCache.get(pending) : undefined;
    if (row?.isConnected) {
      pendingMeasureTailKeyRef.current = null;
      const height = Math.round(row.getBoundingClientRect().height);
      if (height > 0) list.resizeItem(list.indexFromElement(row), height);
    }
    if (sent || appended || row?.isConnected) {
      scrollToEndNow("instant");
    }
  });

  React.useLayoutEffect(() => {
    if (!active) return;
    lastVisibleStateRef.current = {
      itemsSig,
      activitySequence: resolvedActivitySequence,
      tailContentSig,
    };
  }, [active, itemsSig, resolvedActivitySequence, tailContentSig]);

  // Passively reconcile mounted row heights and container height once tail
  // content or floating dock height settles (e.g. after a background-task
  // auto-resume finishes streaming into an existing tail row).
  React.useEffect(() => {
    if (!active || itemsRef.current.length === 0) return;
    const timer = window.setTimeout(() => {
      scheduleReconcileMountedRows(true);
    }, 120);
    return () => window.clearTimeout(timer);
  }, [active, itemsSig, tailContentSig, bottomInset, scheduleReconcileMountedRows]);

  React.useLayoutEffect(() => {
    const pending = pendingReveal.current;
    if (!active || !pending) return;
    const index = itemIndex(pending.id);
    if (index < 0) {
      clearPendingReveal();
      return;
    }
    const now = performance.now();
    const shifted = index !== pending.index;
    if (shifted && (now <= pending.until || requestedAtStart.current)) {
      pending.index = index;
      pending.until = Math.max(pending.until, now + revealSettleMs);
      scrollToTarget(index, pending.align);
    } else if (now > pending.until && !requestedAtStart.current) {
      clearPendingReveal();
    }
  }, [active, items, list, itemIndex, clearPendingReveal, scrollToTarget]);

  React.useEffect(
    () => () => {
      if (
        activeRef.current &&
        !atEndRef.current &&
        !stickingToEndRef.current &&
        (!programmaticPositionRef.current || rememberProgrammaticRef.current)
      ) {
        const el = viewport.current;
        if (el && el.clientHeight > 0) {
          const end = el.scrollHeight - el.clientHeight - el.scrollTop <= 2;
          recordScrollPositionRef.current(el.scrollTop, end, true);
        }
      }
      if (realignFrame.current !== null) {
        cancelAnimationFrame(realignFrame.current);
        realignFrame.current = null;
      }
      cancelReconcileMountedRows();
    },
    [cancelReconcileMountedRows],
  );

  const totalSize = list.getTotalSize();
  const liveRows = active ? list.getVirtualItems() : [];
  if (active && liveRows.length > 0) {
    retainedRows.current = liveRows;
  } else if (items.length === 0) {
    retainedRows.current = [];
  }
  // Keep the visible window frozen while a retained panel is hidden so
  // switching away and back never unmounts and rebuilds Markdown or code blocks.
  const rows =
    active && (liveRows.length > 0 || items.length === 0)
      ? liveRows
      : retainedRows.current.filter(
          (row) =>
            row.index < items.length && getItemKey(row.index) === row.key,
        );
  // Overscan can include the first row while the reader is still at the end.
  const nearStart = list.range?.startIndex === 0;
  React.useEffect(() => {
    if (!active || inert || !items.length) return;
    if (!nearStart) {
      requestedAtStart.current = false;
      return;
    }
    if (!onLoadEarlier) return;
    const node = viewport.current;
    if (!node) return;
    const cachedHeight = list.scrollRect?.height ?? 0;
    const clientHeight = cachedHeight > 0 ? cachedHeight : node.clientHeight;
    if (!clientHeight) return;
    if (
      totalSize <= clientHeight ||
      (!atEnd &&
        !atEndRef.current &&
        !stickingToEndRef.current &&
        (cachedHeight > 0 ? totalSize : node.scrollHeight) -
          clientHeight -
          node.scrollTop >
          2 &&
        !requestedAtStart.current)
    ) {
      requestedAtStart.current = true;
      onLoadEarlier();
    }
  }, [active, inert, nearStart, atEnd, totalSize, items.length, onLoadEarlier, list]);

  React.useLayoutEffect(() => {
    const prev = prevBottomInsetRef.current;
    if (bottomInset === prev) return;
    if (!active) return;
    prevBottomInsetRef.current = bottomInset;
    if (pendingReveal.current) return;
    const node = viewport.current;
    const delta = bottomInset - prev;
    const cachedHeight = list.scrollRect?.height ?? 0;
    const knownScrollTop = Math.max(
      list.scrollOffset ?? 0,
      lastWrittenScrollTop.current ?? 0,
      lastObservedScrollTopRef.current ?? 0,
    );
    const wasAtEnd =
      atEndRef.current &&
      (stickingToEndRef.current ||
        node === null ||
        (cachedHeight > 0
          ? list.getTotalSize() -
              Math.max(0, delta) -
              cachedHeight -
              knownScrollTop <=
            6
          : node.clientHeight <= 0 ||
            node.scrollHeight -
              Math.max(0, delta) -
              node.clientHeight -
              node.scrollTop <=
              6));
    if (wasAtEnd) {
      scrollToEndNow("instant");
    } else if (node) {
      const clientHeight = cachedHeight > 0 ? cachedHeight : node.clientHeight;
      if (clientHeight > 0) {
        const scrollHeight =
          cachedHeight > 0 ? list.getTotalSize() : node.scrollHeight;
        const end = scrollHeight - clientHeight - knownScrollTop <= 2;
        atEndRef.current = end;
        setAtEnd(end);
      }
    }
  }, [active, bottomInset, scrollToEndNow, list]);

  return (
    <div
      className="relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
      style={
        bottomInset > 0
          ? ({ "--timeline-bottom-inset": `${bottomInset}px` } as React.CSSProperties)
          : undefined
      }
    >
      <div
        ref={viewport}
        className="chat-scroll scrollbar-gutter-stable overscroll-contain"
        role="region"
        aria-label={t("chat.conversation")}
        tabIndex={0}
        inert={inert}
        onWheel={(event) => {
          markManualInteraction();
          if (event.deltaY > 0) {
            scheduleReconcileMountedRows(false, true);
          }
        }}
        onTouchStart={markManualInteraction}
        onPointerDown={markManualInteraction}
        onKeyDown={(event) => {
          if (scrollKeys.has(event.key)) {
            markManualInteraction();
            if (
              event.key === "ArrowDown" ||
              event.key === "PageDown" ||
              event.key === "End" ||
              event.key === " "
            ) {
              scheduleReconcileMountedRows(false, true);
            }
          }
        }}
        onScroll={({ currentTarget }) => {
          if (!activeRef.current) return;
          const rectHeight = list.scrollRect?.height ?? 0;
          const observedTop = lastObservedScrollTopRef.current;
          lastObservedScrollTopRef.current = null;
          const top = observedTop ?? currentTarget.scrollTop;
          const height =
            rectHeight > 0 ? list.getTotalSize() : currentTarget.scrollHeight;
          const clientHeight =
            rectHeight > 0 ? rectHeight : currentTarget.clientHeight;
          if (clientHeight <= 0) return;
          const prevMetrics = lastScrollMetricsRef.current;
          lastScrollMetricsRef.current = { top, height };
          const end = height - clientHeight - top <= 2;
          if (stickingToEndRef.current) {
            if (end) {
              stickingToEndRef.current = false;
            } else {
              const scrolledUpward =
                prevMetrics !== null &&
                top < prevMetrics.top - 2 &&
                height >= prevMetrics.height - 2;
              if (!scrolledUpward) return;
              stickingToEndRef.current = false;
            }
          }
          if (
            pendingReveal.current &&
            realignFrame.current === null &&
            lastWrittenScrollTop.current !== null &&
            list.getTotalSize() === lastTotalSize.current &&
            Math.abs(top - lastWrittenScrollTop.current) > 4
          ) {
            const pending = pendingReveal.current;
            const expectedOffset =
              pending.align === "start" && pending.index === 0
                ? 0
                : list.getOffsetForIndex(pending.index, pending.align)?.[0];
            if (
              expectedOffset !== undefined &&
              Math.abs(top - expectedOffset) <= 4
            ) {
              lastWrittenScrollTop.current = top;
            } else {
              programmaticPositionRef.current = false;
              clearPendingReveal();
            }
          }
          if (programmaticPositionRef.current) {
            const matchesProgrammatic =
              pendingReveal.current !== null ||
              (lastWrittenScrollTop.current !== null &&
                Math.abs(top - lastWrittenScrollTop.current) <= 4);
            if (matchesProgrammatic) {
              if (lastWrittenScrollTop.current !== null) {
                lastWrittenScrollTop.current = top;
              }
              atEndRef.current = end;
              setAtEnd(end);
              return;
            }
            programmaticPositionRef.current = false;
            lastWrittenScrollTop.current = null;
          }
          if (clientHeight > 0) {
            recordScrollPosition(top, end);
          }
        }}
      >
        <div
          ref={list.containerRef}
          role="log"
          aria-relevant="additions text"
          aria-busy={busy}
          className={cn(
            "conversation relative flex min-h-full flex-col",
            !items.length && "px-[var(--conversation-gutter)] py-8",
            className,
          )}
          style={
            !items.length && bottomInset > 0
              ? { paddingBottom: bottomInset + 32 }
              : undefined
          }
        >
          {rows.map((row) => (
            <TimelineRow
              key={row.key}
              id={messageId(items[row.index])}
              index={row.index}
              measure={list.measureElement}
              item={items[row.index]}
              render={children}
            />
          ))}
          {!items.length && empty}
        </div>
        {onLoadNewer && (
          <div
            className={cn("flex justify-center", bottomInset <= 0 && "pb-14")}
            style={bottomInset > 0 ? { paddingBottom: bottomInset + 28 } : undefined}
          >
            <Button
              variant="ghost"
              size="sm"
              disabled={loadingNewer}
              onClick={onLoadNewer}
            >
              {t("chat.loadNewer")}
            </Button>
          </div>
        )}
      </div>
      {notice && !inert && (
        <div className="absolute inset-x-0 top-0 z-10 mx-auto w-fit max-w-full bg-background">
          {notice}
        </div>
      )}
      {!notice && resumedSaved && !atEnd && !inert && (
        <div className="pointer-events-none absolute inset-x-0 top-2.5 z-10 flex justify-center px-3">
          <div className="floating-surface pointer-events-auto inline-flex items-center gap-2 rounded-full border border-[var(--surface-border)] px-3 py-1 text-xs text-muted-foreground">
            <span>{t("chat.resumedReadingPosition")}</span>
            <button
              type="button"
              className="font-medium text-foreground transition-colors hover:text-foreground/80"
              onClick={() => {
                clearPendingReveal();
                programmaticPositionRef.current = false;
                rememberProgrammaticRef.current = false;
                lastWrittenScrollTop.current = null;
                if (onLatest) {
                  if (historyId) positions?.delete(historyId);
                  setResumedSaved(false);
                  onLatest();
                  requestAnimationFrame(() => controls.current?.scrollToEnd());
                } else scrollToEndNow("instant");
              }}
            >
              {t("chat.jumpToBottom")}
            </button>
          </div>
        </div>
      )}
      {(!atEnd || onLoadNewer) && !inert && (
        <Button
          type="button"
          variant="outline"
          size="icon-sm"
          className="timeline-scroll-latest absolute left-1/2 -translate-x-1/2 rounded-full"
          style={{ bottom: bottomInset > 0 ? bottomInset + 6 : 16 }}
          aria-label={t("chat.latest")}
          title={t("chat.latest")}
          onClick={() => {
            clearPendingReveal();
            programmaticPositionRef.current = false;
            rememberProgrammaticRef.current = false;
            lastWrittenScrollTop.current = null;
            if (onLatest) {
              if (historyId) positions?.delete(historyId);
              setResumedSaved(false);
              onLatest();
              requestAnimationFrame(() => controls.current?.scrollToEnd());
            } else scrollToEndNow("instant");
          }}
        >
          <ArrowDown />
        </Button>
      )}
      {overlay}
    </div>
  );
}
