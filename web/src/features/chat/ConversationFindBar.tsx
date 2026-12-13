import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { AnimatePresence, motion } from "motion/react";
import { ChevronDown, ChevronUp, LoaderCircle, Search, X } from "lucide-react";
import { useTranslation } from "react-i18next";
import { clientApi } from "@/api/client";
import type { ConversationFindMatch } from "@/api/types.gen";
import { Button } from "@/components/ui/button";
import { useMessageScroller } from "@/components/ui/message-scroller";
import { usePrefersReducedMotion } from "@/hooks/usePrefersReducedMotion";
import { cn } from "@/lib/utils";
import {
  clearPanelFindHighlights,
  findEntryRanges,
  setPanelFindHighlights,
} from "./conversationFindDom";
import {
  fromBackendMatches,
  locateAnchorOccurrence,
  mergeFindHits,
  pickInitialFindIndex,
  resolveFindOccurrence,
  stepFindIndex,
  totalFindOccurrences,
  type FindAnchor,
  type FindEntryHit,
  type FindOccurrence,
} from "./conversationFindModel";

export type ConversationFindScope =
  | { kind: "chat"; chatId: string }
  | { kind: "topic"; sessionId: string }
  | { kind: "shared"; id: string };

type ActiveFindContextValue = {
  entryId: string;
  subSessionId?: string;
} | null;

export const ConversationFindContext =
  createContext<ActiveFindContextValue>(null);

export function useConversationFindTarget() {
  return useContext(ConversationFindContext);
}

type PendingNavigation = {
  entryId: string;
  anchorId?: string;
  occurrenceIndex: number;
  requestedAnchor: boolean;
  requestedScroll: boolean;
};

function scopeKeyOf(scope: ConversationFindScope): string {
  switch (scope.kind) {
    case "chat":
      return `chat:${scope.chatId}`;
    case "topic":
      return `topic:${scope.sessionId}`;
    case "shared":
      return `shared:${scope.id}`;
  }
}

function mapsEqual(
  a: ReadonlyMap<string, number>,
  b: ReadonlyMap<string, number>,
): boolean {
  if (a.size !== b.size) return false;
  for (const [key, value] of a) {
    if (b.get(key) !== value) return false;
  }
  return true;
}

function findFirstVisibleRange(
  viewport: HTMLElement,
  rangesByEntry: ReadonlyMap<string, Range[]>,
  loadedOrder: readonly string[],
): { match: FindAnchor | null; firstVisibleLoadedIndex: number | undefined } {
  const box = viewport.getBoundingClientRect();
  const topEdge = box.top + 48;
  const bottomEdge = box.bottom;

  let firstVisibleLoadedIndex: number | undefined;
  let visibleMatch: FindAnchor | null = null;

  const entryNodes = viewport.querySelectorAll<HTMLElement>("[data-message-id]");
  const mountedRects = new Map<string, DOMRect>();
  for (const el of entryNodes) {
    const id = el.dataset.messageId;
    if (id) mountedRects.set(id, el.getBoundingClientRect());
  }

  for (let i = 0; i < loadedOrder.length; i++) {
    const id = loadedOrder[i];
    const rect = mountedRects.get(id);
    if (!rect) continue;
    if (rect.bottom > box.top && rect.top < bottomEdge) {
      if (firstVisibleLoadedIndex === undefined) {
        firstVisibleLoadedIndex = i;
      }
      if (!visibleMatch) {
        const ranges = rangesByEntry.get(id);
        if (ranges) {
          for (let j = 0; j < ranges.length; j++) {
            const range = ranges[j];
            const r = range.getBoundingClientRect();
            const startEl =
              range.startContainer.nodeType === Node.ELEMENT_NODE
                ? (range.startContainer as Element)
                : range.startContainer.parentElement;
            const collapsed = startEl?.closest<HTMLElement>(
              '[data-user-message-collapsed="true"]',
            );
            if (
              collapsed &&
              r.bottom > collapsed.getBoundingClientRect().bottom - 52
            ) {
              continue;
            }
            if (r.bottom > topEdge && r.top < bottomEdge) {
              visibleMatch = { entryId: id, occurrenceIndex: j };
              break;
            }
          }
        }
      }
    }
  }

  return { match: visibleMatch, firstVisibleLoadedIndex };
}

export function useConversationFind({
  scope,
  active,
  focused = active,
  findRequestKey,
  onFindHandled,
  loadedOrder,
  computeLocalHits,
  hasNewer,
  onNeedAnchor,
}: {
  scope: ConversationFindScope;
  active: boolean;
  focused?: boolean;
  findRequestKey: number;
  onFindHandled?: (key: number) => void;
  loadedOrder: readonly string[];
  computeLocalHits: (query: string) => FindEntryHit[];
  hasNewer: boolean;
  onNeedAnchor?: (anchorId: string) => void;
}) {
  const panelId = useId();
  const scroller = useMessageScroller();
  const scopeKey = scopeKeyOf(scope);

  const [open, setOpen] = useState(false);
  const [focusTick, setFocusTick] = useState(0);
  const [query, setQuery] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");
  const [domCounts, setDomCounts] = useState<Map<string, number>>(
    () => new Map(),
  );
  const [activeIndex, setActiveIndex] = useState(-1);

  const inputRef = useRef<HTMLInputElement>(null);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const lastHandledKeyRef = useRef(0);
  const domRangesRef = useRef<Map<string, Range[]>>(new Map());
  const activeAnchorRef = useRef<FindAnchor | null>(null);
  const needsInitialPickRef = useRef(false);
  const pendingNavRef = useRef<PendingNavigation | null>(null);
  const scanFrameRef = useRef<number | null>(null);

  const trimmedQuery = query.trim();

  // Reset find state when the conversation scope changes.
  const prevScopeRef = useRef(scopeKey);
  useEffect(() => {
    if (prevScopeRef.current === scopeKey) return;
    prevScopeRef.current = scopeKey;
    setOpen(false);
    setQuery("");
    setDebouncedQuery("");
    setActiveIndex(-1);
    setDomCounts(new Map());
    domRangesRef.current = new Map();
    activeAnchorRef.current = null;
    pendingNavRef.current = null;
    clearPanelFindHighlights(panelId);
  }, [scopeKey, panelId]);

  // Debounce backend query slightly while DOM/local highlights update immediately.
  useEffect(() => {
    if (!open || !trimmedQuery) {
      setDebouncedQuery("");
      return;
    }
    const timer = window.setTimeout(() => {
      setDebouncedQuery(trimmedQuery);
    }, 100);
    return () => window.clearTimeout(timer);
  }, [open, trimmedQuery]);

  // Focus and select input after React commits the open find bar.
  useEffect(() => {
    if (!open || !focusTick) return;
    const input = inputRef.current;
    if (!input) return;
    input.focus({ preventScroll: true });
    input.select();
  }, [open, focusTick]);

  // Respond to external Cmd/Ctrl+F or menu Find trigger for this scope.
  useEffect(() => {
    if (!findRequestKey || findRequestKey === lastHandledKeyRef.current) return;
    lastHandledKeyRef.current = findRequestKey;
    onFindHandled?.(findRequestKey);
    if (!active) return;
    if (!open) {
      const currentFocus = document.activeElement;
      previousFocusRef.current =
        currentFocus instanceof HTMLElement ? currentFocus : null;
      if (trimmedQuery) {
        needsInitialPickRef.current = true;
      }
      setOpen(true);
    }
    setFocusTick((count) => count + 1);
  }, [findRequestKey, active, open, trimmedQuery, onFindHandled]);

  const close = useCallback(() => {
    setOpen(false);
    pendingNavRef.current = null;
    clearPanelFindHighlights(panelId);
    const restore = previousFocusRef.current;
    previousFocusRef.current = null;
    requestAnimationFrame(() => {
      if (restore?.isConnected) {
        restore.focus({ preventScroll: true });
      } else {
        scroller.current?.getViewport()?.focus({ preventScroll: true });
      }
    });
  }, [panelId, scroller]);

  const onQueryChange = useCallback((next: string) => {
    setQuery(next);
    activeAnchorRef.current = null;
    pendingNavRef.current = null;
    needsInitialPickRef.current = next.trim().length > 0;
    if (!next.trim()) {
      setActiveIndex(-1);
    }
  }, []);

  // Backend full-history search for Chat and Topic conversations.
  const useBackend =
    open &&
    active &&
    scope.kind !== "shared" &&
    debouncedQuery.length > 0 &&
    debouncedQuery === trimmedQuery;

  const backendQuery = useQuery({
    queryKey: ["message-search", "conversation", scopeKey, debouncedQuery],
    queryFn: ({ client, signal }) => {
      const params = new URLSearchParams({ query: debouncedQuery });
      if (scope.kind === "chat") params.set("chatId", scope.chatId);
      else if (scope.kind === "topic") params.set("sessionId", scope.sessionId);
      return clientApi<ConversationFindMatch[]>(
        client,
        `/search/conversation?${params}`,
        undefined,
        "GET",
        signal,
      );
    },
    enabled: useBackend,
    staleTime: 10_000,
    retry: false,
  });

  const backendReady =
    scope.kind !== "shared" &&
    useBackend &&
    backendQuery.isSuccess &&
    !backendQuery.isPlaceholderData;

  const backendHits = useMemo(
    () => (backendReady ? fromBackendMatches(backendQuery.data) : []),
    [backendReady, backendQuery.data],
  );

  const localHits = useMemo(
    () => (open && trimmedQuery ? computeLocalHits(trimmedQuery) : []),
    [open, trimmedQuery, computeLocalHits],
  );

  const hits = useMemo(
    () =>
      open && trimmedQuery
        ? mergeFindHits({
            backendHits,
            backendReady,
            localHits,
            loadedOrder,
            domCounts,
          })
        : [],
    [
      open,
      trimmedQuery,
      backendHits,
      backendReady,
      localHits,
      loadedOrder,
      domCounts,
    ],
  );

  const total = useMemo(() => totalFindOccurrences(hits), [hits]);
  const activeOccurrence: FindOccurrence | null = useMemo(
    () => resolveFindOccurrence(hits, activeIndex),
    [hits, activeIndex],
  );
  const activeOccurrenceRef = useRef<FindOccurrence | null>(activeOccurrence);
  activeOccurrenceRef.current = activeOccurrence;

  const loadedSet = useMemo(() => new Set(loadedOrder), [loadedOrder]);

  // Paint CSS Custom Highlights and satisfy any pending range scroll.
  const paintHighlights = useCallback(
    (target: FindOccurrence | null) => {
      if (!open || !active || !trimmedQuery) {
        clearPanelFindHighlights(panelId);
        return;
      }
      const all: Range[] = [];
      for (const ranges of domRangesRef.current.values()) {
        for (const range of ranges) all.push(range);
      }
      const current = target
        ? (domRangesRef.current.get(target.entryId)?.[target.occurrenceIndex] ??
          null)
        : null;
      setPanelFindHighlights(panelId, all, current);
    },
    [open, active, trimmedQuery, panelId],
  );

  const tryFinishPendingNav = useCallback(
    (rangesByEntry: ReadonlyMap<string, Range[]>) => {
      const pending = pendingNavRef.current;
      if (!pending || !active || !open) return;

      const entryRanges = rangesByEntry.get(pending.entryId);
      const range =
        entryRanges?.[
          Math.min(pending.occurrenceIndex, Math.max(0, entryRanges.length - 1))
        ];
      if (range) {
        scroller.current?.scrollRangeIntoView(range);
        pendingNavRef.current = null;
        return;
      }

      if (loadedSet.has(pending.entryId)) {
        if (!pending.requestedScroll) {
          pending.requestedScroll = true;
          scroller.current?.scrollToMessage(pending.entryId, "center");
        }
        return;
      }

      if (!pending.requestedAnchor && onNeedAnchor) {
        pending.requestedAnchor = true;
        onNeedAnchor(pending.anchorId ?? pending.entryId);
      }
    },
    [active, open, loadedSet, scroller, onNeedAnchor],
  );

  const scanDom = useCallback(() => {
    const viewport = scroller.current?.getViewport();
    if (!open || !active || !trimmedQuery || !viewport) {
      domRangesRef.current = new Map();
      clearPanelFindHighlights(panelId);
      setDomCounts((prev) => (prev.size === 0 ? prev : new Map()));
      return;
    }

    const nextRanges = new Map<string, Range[]>();
    const nextCounts = new Map<string, number>();
    const entries = viewport.querySelectorAll<HTMLElement>("[data-message-id]");
    for (const entry of entries) {
      const id = entry.dataset.messageId;
      if (!id) continue;
      const found = findEntryRanges(entry, trimmedQuery);
      nextRanges.set(id, found);
      nextCounts.set(id, found.length);
    }

    domRangesRef.current = nextRanges;
    setDomCounts((prev) => (mapsEqual(prev, nextCounts) ? prev : nextCounts));

    paintHighlights(activeOccurrenceRef.current);
    tryFinishPendingNav(nextRanges);
  }, [
    open,
    active,
    trimmedQuery,
    panelId,
    scroller,
    paintHighlights,
    tryFinishPendingNav,
  ]);

  const scheduleScanDom = useCallback(() => {
    if (scanFrameRef.current !== null) return;
    scanFrameRef.current = requestAnimationFrame(() => {
      scanFrameRef.current = null;
      scanDom();
    });
  }, [scanDom]);

  // Run DOM scan on state changes and observe virtualizer/streaming DOM updates.
  useLayoutEffect(() => {
    scanDom();
  }, [scanDom, loadedOrder]);

  useEffect(() => {
    const viewport = scroller.current?.getViewport();
    if (!open || !active || !trimmedQuery || !viewport) return;

    const observer = new MutationObserver(scheduleScanDom);
    observer.observe(viewport, {
      childList: true,
      subtree: true,
      characterData: true,
    });
    viewport.addEventListener("scroll", scheduleScanDom, { passive: true });
    return () => {
      observer.disconnect();
      viewport.removeEventListener("scroll", scheduleScanDom);
      if (scanFrameRef.current !== null) {
        cancelAnimationFrame(scanFrameRef.current);
        scanFrameRef.current = null;
      }
    };
  }, [open, active, trimmedQuery, scroller, scheduleScanDom, loadedOrder]);

  // Clear highlights whenever hidden or unmounted.
  useEffect(() => {
    if (!open || !active || !trimmedQuery) {
      clearPanelFindHighlights(panelId);
    }
    return () => {
      clearPanelFindHighlights(panelId);
    };
  }, [open, active, trimmedQuery, panelId]);

  const navigateTo = useCallback(
    (target: FindOccurrence) => {
      const entryRanges = domRangesRef.current.get(target.entryId);
      const range = entryRanges?.[target.occurrenceIndex];
      if (range) {
        pendingNavRef.current = null;
        paintHighlights(target);
        scroller.current?.scrollRangeIntoView(range);
        return;
      }

      if (loadedSet.has(target.entryId)) {
        pendingNavRef.current = {
          entryId: target.entryId,
          anchorId: target.anchorId,
          occurrenceIndex: target.occurrenceIndex,
          requestedAnchor: true,
          requestedScroll: true,
        };
        scroller.current?.scrollToMessage(target.entryId, "center");
        scheduleScanDom();
        return;
      }

      pendingNavRef.current = {
        entryId: target.entryId,
        anchorId: target.anchorId,
        occurrenceIndex: target.occurrenceIndex,
        requestedAnchor: Boolean(onNeedAnchor),
        requestedScroll: false,
      };
      onNeedAnchor?.(target.anchorId ?? target.entryId);
    },
    [loadedSet, onNeedAnchor, paintHighlights, scroller, scheduleScanDom],
  );

  // Pick initial match or preserve current anchor when hits reconcile.
  useEffect(() => {
    if (!open || !active || !trimmedQuery) {
      setActiveIndex(-1);
      activeAnchorRef.current = null;
      return;
    }
    if (total === 0) {
      setActiveIndex(-1);
      activeAnchorRef.current = null;
      return;
    }

    if (needsInitialPickRef.current) {
      const viewport = scroller.current?.getViewport();
      const visibleInfo = viewport
        ? findFirstVisibleRange(viewport, domRangesRef.current, loadedOrder)
        : { match: null, firstVisibleLoadedIndex: undefined };
      const picked = pickInitialFindIndex({
        hits,
        visibleFirstMatch: visibleInfo.match,
        loadedOrder,
        firstVisibleLoadedIndex: visibleInfo.firstVisibleLoadedIndex,
        hasNewer,
      });
      if (picked >= 0) {
        const resolved = resolveFindOccurrence(hits, picked);
        setActiveIndex(picked);
        activeAnchorRef.current = resolved
          ? {
              entryId: resolved.entryId,
              occurrenceIndex: resolved.occurrenceIndex,
            }
          : null;
        // Lock once a visible match is chosen or backend hits are ready (or shared local-only).
        if (
          visibleInfo.match ||
          backendReady ||
          scope.kind === "shared"
        ) {
          needsInitialPickRef.current = false;
        }
        if (resolved && !visibleInfo.match) {
          navigateTo(resolved);
        } else if (resolved) {
          paintHighlights(resolved);
        }
      }
      return;
    }

    const anchor = activeAnchorRef.current;
    if (anchor) {
      const relocated = locateAnchorOccurrence(hits, anchor);
      if (relocated >= 0) {
        if (relocated !== activeIndex) setActiveIndex(relocated);
        return;
      }
    }

    const clamped = Math.min(Math.max(0, activeIndex), total - 1);
    const fallback = resolveFindOccurrence(hits, clamped);
    setActiveIndex(clamped);
    activeAnchorRef.current = fallback
      ? {
          entryId: fallback.entryId,
          occurrenceIndex: fallback.occurrenceIndex,
        }
      : null;
  }, [
    open,
    active,
    trimmedQuery,
    hits,
    total,
    activeIndex,
    loadedOrder,
    hasNewer,
    backendReady,
    scope.kind,
    scroller,
    navigateTo,
    paintHighlights,
  ]);

  // Retry pending navigation whenever loadedOrder changes (e.g. after setAnchor loads a new page).
  useEffect(() => {
    if (!pendingNavRef.current) return;
    tryFinishPendingNav(domRangesRef.current);
  }, [loadedOrder, tryFinishPendingNav]);

  // Update active highlight whenever activeOccurrence changes.
  useEffect(() => {
    paintHighlights(activeOccurrence);
  }, [activeOccurrence, paintHighlights]);

  const step = useCallback(
    (delta: 1 | -1) => {
      if (total <= 0) return;
      needsInitialPickRef.current = false;
      const nextIdx = stepFindIndex(activeIndex, total, delta);
      const target = resolveFindOccurrence(hits, nextIdx);
      if (!target) return;
      setActiveIndex(nextIdx);
      activeAnchorRef.current = {
        entryId: target.entryId,
        occurrenceIndex: target.occurrenceIndex,
      };
      navigateTo(target);
    },
    [activeIndex, total, hits, navigateTo],
  );

  // Support Esc / Cmd+G / F3 while the find bar is open on the active pane.
  useEffect(() => {
    if (!open || !active || !focused) return;
    function onKeyDown(event: KeyboardEvent) {
      if (event.isComposing) return;
      if (event.key === "Escape") {
        // Let open dialogs/popovers handle their own Escape first.
        if (
          document.querySelector(
            ':is([role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"])[data-state="open"]',
          )
        )
          return;
        event.preventDefault();
        event.stopPropagation();
        close();
        return;
      }
      const isFindAgain =
        event.key === "F3" ||
        ((event.metaKey || event.ctrlKey) &&
          !event.altKey &&
          event.key.toLowerCase() === "g");
      if (isFindAgain && trimmedQuery) {
        event.preventDefault();
        event.stopPropagation();
        step(event.shiftKey ? -1 : 1);
      }
    }
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [open, active, focused, trimmedQuery, close, step]);

  const contextValue = useMemo<ActiveFindContextValue>(
    () =>
      open && active && activeOccurrence
        ? {
            entryId: activeOccurrence.entryId,
            subSessionId: activeOccurrence.subSessionId,
          }
        : null,
    [open, active, activeOccurrence],
  );

  const searching =
    open &&
    Boolean(trimmedQuery) &&
    scope.kind !== "shared" &&
    (trimmedQuery !== debouncedQuery || backendQuery.isFetching);

  return {
    open,
    query,
    trimmedQuery,
    total,
    current: activeIndex >= 0 && total > 0 ? activeIndex + 1 : 0,
    searching,
    inputRef,
    contextValue,
    onQueryChange,
    onNext: () => step(1),
    onPrevious: () => step(-1),
    onClose: close,
  };
}

export function ConversationFindBar({
  open,
  query,
  current,
  total,
  searching,
  placeholder,
  inputRef,
  onQueryChange,
  onNext,
  onPrevious,
  onClose,
  className,
}: {
  open: boolean;
  query: string;
  current: number;
  total: number;
  searching: boolean;
  placeholder: string;
  inputRef: React.RefObject<HTMLInputElement | null>;
  onQueryChange: (value: string) => void;
  onNext: () => void;
  onPrevious: () => void;
  onClose: () => void;
  className?: string;
}) {
  const { t } = useTranslation();
  const reduceMotion = usePrefersReducedMotion();
  const hasQuery = query.trim().length > 0;
  const noMatches = hasQuery && !searching && total === 0;

  return (
    <AnimatePresence>
      {open && (
        <motion.div
          key="conversation-find-bar"
          role="search"
          aria-label={t("conversationFind.label")}
          initial={reduceMotion ? false : { opacity: 0, y: -6 }}
          animate={{ opacity: 1, y: 0 }}
          exit={reduceMotion ? { opacity: 0 } : { opacity: 0, y: -6 }}
          transition={
            reduceMotion ? { duration: 0 } : { duration: 0.14, ease: "easeOut" }
          }
          className={cn(
            "conversation-find-bar floating-surface absolute top-3 right-3 z-20 flex h-10 w-[min(22rem,calc(100%-3.25rem))] items-center gap-1 rounded-full pr-1.5 pl-3.5",
            className,
          )}
        >
          <Search
            className="size-4 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
          <input
            ref={inputRef}
            type="search"
            value={query}
            onChange={(event) => onQueryChange(event.target.value)}
            onKeyDown={(event) => {
              if (event.nativeEvent.isComposing) return;
              if (event.key === "Enter") {
                event.preventDefault();
                if (event.shiftKey) onPrevious();
                else onNext();
              } else if (event.key === "Escape") {
                event.preventDefault();
                event.stopPropagation();
                onClose();
              }
            }}
            placeholder={placeholder}
            aria-label={placeholder}
            autoComplete="off"
            autoCorrect="off"
            autoCapitalize="off"
            spellCheck={false}
            className="conversation-find-input min-w-0 flex-1 bg-transparent px-1.5 text-[13px] text-foreground outline-none placeholder:text-muted-foreground"
          />
          {hasQuery && (
            <div className="flex shrink-0 items-center gap-0.5">
              <span
                className={cn(
                  "px-1.5 text-xs tabular-nums select-none",
                  noMatches ? "text-muted-foreground/70" : "text-muted-foreground",
                )}
              >
                {searching && total === 0 ? (
                  <LoaderCircle
                    className="size-3.5 animate-spin"
                    aria-hidden="true"
                  />
                ) : (
                  `${current} / ${total}`
                )}
              </span>
              <span className="sr-only" role="status" aria-live="polite">
                {searching && total === 0
                  ? ""
                  : total > 0
                    ? t("conversationFind.status", { current, total })
                    : t("conversationFind.statusEmpty")}
              </span>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                className="rounded-full text-muted-foreground hover:text-foreground"
                disabled={total === 0}
                aria-label={t("conversationFind.previous")}
                title={t("conversationFind.previous")}
                onClick={onPrevious}
              >
                <ChevronUp />
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                className="rounded-full text-muted-foreground hover:text-foreground"
                disabled={total === 0}
                aria-label={t("conversationFind.next")}
                title={t("conversationFind.next")}
                onClick={onNext}
              >
                <ChevronDown />
              </Button>
            </div>
          )}
          <span
            className="mx-0.5 h-4 w-px shrink-0 bg-border"
            aria-hidden="true"
          />
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            className="rounded-full text-muted-foreground hover:text-foreground"
            aria-label={t("conversationFind.close")}
            title={t("conversationFind.close")}
            onClick={onClose}
          >
            <X />
          </Button>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
