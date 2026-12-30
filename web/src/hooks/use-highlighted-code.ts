import * as React from "react";

import {
  getLastManualScrollAt,
  useMessageScrollerStore,
} from "@/components/ui/message-scroller";
import {
  getLoadedHighlighterSync,
  loadHighlighter,
  type CodeHighlighter,
} from "@/lib/highlighter";

// Tokenize tiny snippets inline, but defer larger uncached code blocks off
// Frame 1 with a tight per-frame time budget so cold switches and fast
// scrolling never accumulate multi-block tokenization into a single long frame.
const SYNC_HIGHLIGHT_CHAR_LIMIT = 120;
const HIGHLIGHT_FRAME_BUDGET_MS = 4;
const MANUAL_SCROLL_YIELD_MS = 220;

type HighlightJob = {
  run: () => void;
  cancelled: boolean;
};

const highlightQueue: HighlightJob[] = [];
let highlightScheduled = false;

function scheduleHighlightFlush() {
  if (highlightScheduled || highlightQueue.length === 0) return;
  highlightScheduled = true;
  const runBatch = () => {
    highlightScheduled = false;
    const now = performance.now();
    const yieldUntil = getLastManualScrollAt() + MANUAL_SCROLL_YIELD_MS;
    if (now < yieldUntil) {
      highlightScheduled = true;
      window.setTimeout(runBatch, Math.ceil(yieldUntil - now));
      return;
    }
    const deadline = now + HIGHLIGHT_FRAME_BUDGET_MS;
    while (highlightQueue.length > 0) {
      const job = highlightQueue.shift()!;
      if (job.cancelled) continue;
      job.run();
      if (performance.now() >= deadline) break;
    }
    if (highlightQueue.length > 0) {
      scheduleHighlightFlush();
    }
  };
  // Yield past the current paint frame before doing deferred tokenization.
  requestAnimationFrame(() => {
    const wait =
      getLastManualScrollAt() + MANUAL_SCROLL_YIELD_MS - performance.now();
    window.setTimeout(runBatch, wait > 0 ? Math.ceil(wait) : 0);
  });
}

function enqueueHighlight(run: () => void): () => void {
  const job: HighlightJob = { run, cancelled: false };
  highlightQueue.push(job);
  scheduleHighlightFlush();
  return () => {
    job.cancelled = true;
  };
}

export function useHighlightedCode(value: string, language: string) {
  // A trailing newline would render as an extra empty line.
  const code = value.endsWith("\n") ? value.slice(0, -1) : value;
  const scrollerStore = useMessageScrollerStore();
  const syncHighlighter = getLoadedHighlighterSync(language);
  const [loaded, setLoaded] = React.useState<{
    language: string;
    highlighter: CodeHighlighter | null;
  } | null>(() =>
    syncHighlighter ? { language, highlighter: syncHighlighter } : null,
  );
  const highlighter =
    syncHighlighter ??
    (loaded?.language === language ? loaded.highlighter : null);
  const [deferred, setDeferred] = React.useState<{
    highlighter: CodeHighlighter;
    code: string;
    lines: React.ReactNode[];
  } | null>(null);

  React.useEffect(() => {
    if (syncHighlighter) return;
    let cancelled = false;

    loadHighlighter(language)
      .then((next) => {
        if (!cancelled) {
          React.startTransition(() => {
            setLoaded({ language, highlighter: next });
          });
        }
      })
      .catch(() => {});

    return () => {
      cancelled = true;
    };
  }, [language, syncHighlighter]);

  // Cache completed highlighted lines in a ref so streaming appends mutate the
  // cache in amortized O(1) without calling setState during render (avoiding
  // double-renders per newline and O(L^2) array copying).
  const cacheRef = React.useRef<{
    highlighter: CodeHighlighter | null;
    seenCode: string;
    text: string;
    lines: React.ReactNode[];
    state?: Parameters<CodeHighlighter["highlight"]>[1];
  }>({ highlighter: null, seenCode: "", text: "", lines: [] });

  // Even cached multi-line blocks can contain hundreds of spans. Mount them
  // after the first paint, just as for uncached blocks.
  const deferBlock =
    code.length > SYNC_HIGHLIGHT_CHAR_LIMIT && code.includes("\n");
  const needsDeferredHighlight =
    highlighter !== null &&
    code.length > SYNC_HIGHLIGHT_CHAR_LIMIT &&
    (deferBlock || !highlighter.getCached(code)) &&
    !(deferred?.highlighter === highlighter && deferred.code === code);

  React.useEffect(() => {
    if (!highlighter || !needsDeferredHighlight) return;
    // Skip if incremental streaming already tokenized this block.
    if (
      cacheRef.current.highlighter === highlighter &&
      cacheRef.current.text.length > 0 &&
      cacheRef.current.seenCode === code
    ) {
      return;
    }
    let cancelled = false;
    let cancelJob: (() => void) | null = null;
    let done = false;
    const isPanelActive = () => scrollerStore?.getSnapshot().active !== false;
    const syncQueue = () => {
      if (cancelled || done) return;
      if (!isPanelActive()) {
        cancelJob?.();
        cancelJob = null;
        return;
      }
      if (cancelJob) return;
      cancelJob = enqueueHighlight(() => {
        cancelJob = null;
        if (cancelled || done || !isPanelActive()) return;
        done = true;
        const end = code.lastIndexOf("\n") + 1;
        const { lines, stateBeforeTail } = highlighter.highlightCached(code, end);
        if (end > 0) {
          // Streaming appends mutate the local prefix, never the shared LRU.
          cacheRef.current = {
            highlighter,
            seenCode: code,
            text: code.slice(0, end),
            lines: lines.slice(0, -1),
            state: stateBeforeTail,
          };
        }
        if (cancelled) return;
        React.startTransition(() => {
          setDeferred({ highlighter, code, lines });
        });
      });
    };
    syncQueue();
    const unsubscribe = scrollerStore?.subscribe(syncQueue);
    return () => {
      cancelled = true;
      cancelJob?.();
      cancelJob = null;
      unsubscribe?.();
    };
  }, [code, highlighter, needsDeferredHighlight, scrollerStore]);

  return React.useMemo(() => {
    if (!highlighter) {
      return code.split("\n");
    }

    const cache = cacheRef.current;
    const end = code.lastIndexOf("\n") + 1;
    const isStreamingAppend =
      cache.highlighter === highlighter &&
      cache.seenCode.length > 0 &&
      code.length > cache.seenCode.length &&
      code.startsWith(cache.seenCode) &&
      (cache.text.length > 0 || end <= SYNC_HIGHLIGHT_CHAR_LIMIT);

    if (!isStreamingAppend) {
      // Keep the grammar state seeded by the deferred job on its own commit.
      if (deferred?.highlighter === highlighter && deferred.code === code) {
        return deferred.lines;
      }
      cache.highlighter = highlighter;
      cache.seenCode = code;
      cache.text = "";
      cache.lines = [];
      cache.state = undefined;
      if (code.length <= SYNC_HIGHLIGHT_CHAR_LIMIT) {
        return highlighter.highlightCached(code).lines;
      }
      if (!deferBlock) {
        const cached = highlighter.getCached(code);
        if (cached) return cached.lines;
      }
      return code.split("\n");
    }

    cache.seenCode = code;
    if (end > cache.text.length) {
      const result = highlighter.highlight(
        code.slice(cache.text.length, end - 1),
        cache.state,
      );
      cache.text = code.slice(0, end);
      cache.lines.push(...result.lines);
      cache.state = result.state;
    }

    // The last line is still being written, so it is tokenized on demand.
    const tail = code.slice(end);
    return [...cache.lines, highlighter.highlight(tail, cache.state).lines[0]];
  }, [code, highlighter, deferred, deferBlock]);
}
