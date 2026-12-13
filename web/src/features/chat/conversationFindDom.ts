const FIND_TEXT_ROOT_SELECTOR =
  ".user-message-text, .chat-response, .topic-preview-text";

const EXCLUDED_ANCESTOR_SELECTOR =
  '.run-work, .run-activity, [hidden], [aria-hidden="true"]';

const SKIPPED_DESCENDANT_SELECTOR = [
  "button",
  ".chat-citation",
  '[data-slot="code-block-header"]',
  '[data-slot="code-block-actions"]',
  '[aria-hidden="true"]',
  "[hidden]",
  ".sr-only",
  "script",
  "style",
  "noscript",
  "svg",
  "iframe",
].join(", ");

const BLOCK_TAGS = new Set([
  "ADDRESS",
  "ARTICLE",
  "ASIDE",
  "BLOCKQUOTE",
  "BR",
  "DD",
  "DETAILS",
  "DIALOG",
  "DIV",
  "DL",
  "DT",
  "FIELDSET",
  "FIGCAPTION",
  "FIGURE",
  "FOOTER",
  "FORM",
  "H1",
  "H2",
  "H3",
  "H4",
  "H5",
  "H6",
  "HEADER",
  "HR",
  "LI",
  "MAIN",
  "NAV",
  "OL",
  "P",
  "PRE",
  "SECTION",
  "SUMMARY",
  "TABLE",
  "TBODY",
  "TD",
  "TFOOT",
  "TH",
  "THEAD",
  "TR",
  "UL",
]);

export type TextRun = {
  text: string;
  preserveWhitespace: boolean;
};

export type InlineRunMatch = {
  startRun: number;
  startOffset: number;
  endRun: number;
  endOffset: number;
};

/**
 * Finds all non-overlapping case-insensitive occurrences of `query` in `text`,
 * returning UTF-16 [start, end) ranges in `text`.
 */
export function findTextOffsets(
  text: string,
  query: string,
): Array<{ start: number; end: number }> {
  if (!text || !query) return [];
  const needle = query.toLowerCase();
  if (!needle) return [];

  const lower = text.toLowerCase();
  if (lower.length === text.length) {
    const out: Array<{ start: number; end: number }> = [];
    let from = 0;
    while (from <= lower.length - needle.length) {
      const idx = lower.indexOf(needle, from);
      if (idx < 0) break;
      out.push({ start: idx, end: idx + needle.length });
      from = idx + needle.length;
    }
    return out;
  }

  // Fallback when lowercase expansion changes UTF-16 length (e.g. U+0130).
  const normChars: string[] = [];
  const origStart: number[] = [];
  const origEnd: number[] = [];
  for (let i = 0; i < text.length; i++) {
    const ch = text[i].toLowerCase();
    for (let j = 0; j < ch.length; j++) {
      normChars.push(ch[j]);
      origStart.push(i);
      origEnd.push(i + 1);
    }
  }
  const normalized = normChars.join("");
  const out: Array<{ start: number; end: number }> = [];
  let from = 0;
  while (from <= normalized.length - needle.length) {
    const idx = normalized.indexOf(needle, from);
    if (idx < 0) break;
    out.push({
      start: origStart[idx],
      end: origEnd[idx + needle.length - 1],
    });
    from = idx + needle.length;
  }
  return out;
}

/**
 * Matches `query` across a contiguous sequence of inline text runs, collapsing
 * HTML whitespace outside preserved runs while maintaining exact run offsets.
 */
export function matchInlineRuns(
  runs: readonly TextRun[],
  query: string,
): InlineRunMatch[] {
  const trimmed = query.trim();
  if (!runs.length || !trimmed) return [];

  const allPreserved = runs.every((run) => run.preserveWhitespace);
  const chars: string[] = [];
  const mapRun: number[] = [];
  const mapStart: number[] = [];
  const mapEnd: number[] = [];

  let pendingSpace = false;
  let pendingSpaceRun = -1;
  let pendingSpaceStart = 0;
  let pendingSpaceEnd = 0;

  for (let runIndex = 0; runIndex < runs.length; runIndex++) {
    const { text, preserveWhitespace } = runs[runIndex];
    for (let i = 0; i < text.length; i++) {
      const ch = text[i];
      if (!preserveWhitespace && /\s/.test(ch)) {
        if (chars.length === 0) continue;
        if (!pendingSpace) {
          pendingSpace = true;
          pendingSpaceRun = runIndex;
          pendingSpaceStart = i;
          pendingSpaceEnd = i + 1;
        } else if (pendingSpaceRun === runIndex) {
          pendingSpaceEnd = i + 1;
        }
        continue;
      }
      if (pendingSpace) {
        chars.push(" ");
        mapRun.push(pendingSpaceRun);
        mapStart.push(pendingSpaceStart);
        mapEnd.push(pendingSpaceEnd);
        pendingSpace = false;
      }
      chars.push(ch);
      mapRun.push(runIndex);
      mapStart.push(i);
      mapEnd.push(i + 1);
    }
  }

  const haystack = chars.join("");
  const needle = allPreserved ? trimmed : trimmed.replace(/\s+/g, " ");
  const hits = findTextOffsets(haystack, needle);
  if (!hits.length) return [];

  return hits.map(({ start, end }) => ({
    startRun: mapRun[start],
    startOffset: mapStart[start],
    endRun: mapRun[end - 1],
    endOffset: mapEnd[end - 1],
  }));
}

function isBlockBoundary(el: Element): boolean {
  return (
    BLOCK_TAGS.has(el.tagName) ||
    el.getAttribute("data-slot") === "code-block-line"
  );
}

/**
 * Scans a rendered timeline entry (`[data-message-id="..."]`) and returns exact
 * DOM Ranges for all visible occurrences of `query` in document order.
 */
export function findEntryRanges(entryElement: Element, query: string): Range[] {
  const trimmed = query.trim();
  if (!trimmed) return [];

  const roots = entryElement.querySelectorAll(FIND_TEXT_ROOT_SELECTOR);
  const ranges: Range[] = [];
  const doc = entryElement.ownerDocument;

  for (const root of roots) {
    if (root.closest(EXCLUDED_ANCESTOR_SELECTOR)) continue;
    if (root.getClientRects().length === 0) continue;

    const isUserText = root.classList.contains("user-message-text");
    let segmentNodes: Array<{ node: Text; baseOffset: number }> = [];
    let segmentRuns: TextRun[] = [];

    const flush = () => {
      if (!segmentNodes.length) return;
      const matches = matchInlineRuns(segmentRuns, trimmed);
      for (const hit of matches) {
        const startEntry = segmentNodes[hit.startRun];
        const endEntry = segmentNodes[hit.endRun];
        const startOffset = Math.max(
          0,
          Math.min(
            startEntry.baseOffset + hit.startOffset,
            startEntry.node.data.length,
          ),
        );
        const endOffset = Math.max(
          0,
          Math.min(
            endEntry.baseOffset + hit.endOffset,
            endEntry.node.data.length,
          ),
        );
        const range = doc.createRange();
        range.setStart(startEntry.node, startOffset);
        range.setEnd(endEntry.node, endOffset);
        ranges.push(range);
      }
      segmentNodes = [];
      segmentRuns = [];
    };

    const walk = (node: Node, preserveWhitespace: boolean) => {
      if (node.nodeType === Node.TEXT_NODE) {
        const textNode = node as Text;
        const data = textNode.data;
        if (!data) return;
        if (preserveWhitespace && data.includes("\n")) {
          const lines = data.split("\n");
          let offset = 0;
          for (let i = 0; i < lines.length; i++) {
            if (i > 0) flush();
            const line = lines[i];
            if (line.length > 0) {
              segmentNodes.push({ node: textNode, baseOffset: offset });
              segmentRuns.push({ text: line, preserveWhitespace: true });
            }
            offset += line.length + 1;
          }
          return;
        }
        segmentNodes.push({ node: textNode, baseOffset: 0 });
        segmentRuns.push({ text: data, preserveWhitespace });
        return;
      }

      if (node.nodeType !== Node.ELEMENT_NODE) return;
      const el = node as Element;
      if (el !== root && el.matches(SKIPPED_DESCENDANT_SELECTOR)) return;

      const block = el !== root && isBlockBoundary(el);
      if (block) flush();

      const nextPreserve =
        preserveWhitespace ||
        el.tagName === "PRE" ||
        (isUserText && el.tagName === "P");
      for (let child = el.firstChild; child; child = child.nextSibling) {
        walk(child, nextPreserve);
      }

      if (block) flush();
    };

    walk(root, false);
    flush();
  }

  return ranges;
}

const FIND_HIGHLIGHT_NAME = "conversation-find";
const FIND_CURRENT_HIGHLIGHT_NAME = "conversation-find-current";

const panelHighlights = new Map<
  string,
  { all: Range[]; current: Range | null }
>();

function syncGlobalHighlights() {
  if (
    typeof CSS === "undefined" ||
    !("highlights" in CSS) ||
    typeof Highlight === "undefined"
  )
    return;

  const allRanges: Range[] = [];
  const currentRanges: Range[] = [];

  for (const entry of panelHighlights.values()) {
    for (const range of entry.all) {
      if (range.startContainer.isConnected && range.endContainer.isConnected) {
        allRanges.push(range);
      }
    }
    if (
      entry.current &&
      entry.current.startContainer.isConnected &&
      entry.current.endContainer.isConnected
    ) {
      currentRanges.push(entry.current);
    }
  }

  if (allRanges.length > 0) {
    const allHighlight = new Highlight(...allRanges);
    allHighlight.priority = 1;
    CSS.highlights.set(FIND_HIGHLIGHT_NAME, allHighlight);
  } else {
    CSS.highlights.delete(FIND_HIGHLIGHT_NAME);
  }

  if (currentRanges.length > 0) {
    const currentHighlight = new Highlight(...currentRanges);
    currentHighlight.priority = 2;
    CSS.highlights.set(FIND_CURRENT_HIGHLIGHT_NAME, currentHighlight);
  } else {
    CSS.highlights.delete(FIND_CURRENT_HIGHLIGHT_NAME);
  }
}

export function setPanelFindHighlights(
  panelId: string,
  all: Range[],
  current: Range | null,
) {
  panelHighlights.set(panelId, { all, current });
  syncGlobalHighlights();
}

export type ClipHighlight = {
  role?: "user" | "assistant";
  quote?: string;
  prefix?: string;
  suffix?: string;
};

export type TextAnchor = {
  quote: string;
  prefix?: string;
  suffix?: string;
};

type FlattenedTextMap = {
  text: string;
  nodes: Text[];
  starts: number[];
  ends: number[];
};

function normalizeWhitespace(value: string): string {
  return value.replace(/\s+/g, " ").trim();
}

function collectFlattenedText(roots: readonly Element[]): FlattenedTextMap {
  const chars: string[] = [];
  const nodes: Text[] = [];
  const starts: number[] = [];
  const ends: number[] = [];

  let pendingSpace = false;
  let pendingNode: Text | null = null;
  let pendingStart = 0;
  let pendingEnd = 0;

  const markBreak = () => {
    if (chars.length === 0) return;
    if (!pendingSpace) {
      pendingSpace = true;
      pendingNode = nodes[nodes.length - 1] ?? null;
      pendingStart = ends[ends.length - 1] ?? 0;
      pendingEnd = pendingStart;
    }
  };

  for (const root of roots) {
    if (root.closest(EXCLUDED_ANCESTOR_SELECTOR)) continue;
    if (root.getClientRects().length === 0) continue;
    markBreak();

    const walk = (node: Node) => {
      if (node.nodeType === Node.TEXT_NODE) {
        const textNode = node as Text;
        const data = textNode.data;
        for (let i = 0; i < data.length; i++) {
          const ch = data[i];
          if (/\s/.test(ch)) {
            if (chars.length === 0) continue;
            if (!pendingSpace) {
              pendingSpace = true;
              pendingNode = textNode;
              pendingStart = i;
              pendingEnd = i + 1;
            } else if (pendingNode === textNode) {
              pendingEnd = i + 1;
            }
            continue;
          }
          if (pendingSpace && pendingNode) {
            chars.push(" ");
            nodes.push(pendingNode);
            starts.push(pendingStart);
            ends.push(pendingEnd);
            pendingSpace = false;
            pendingNode = null;
          }
          chars.push(ch);
          nodes.push(textNode);
          starts.push(i);
          ends.push(i + 1);
        }
        return;
      }

      if (node.nodeType !== Node.ELEMENT_NODE) return;
      const el = node as Element;
      if (el !== root && el.matches(SKIPPED_DESCENDANT_SELECTOR)) return;

      const block = el !== root && isBlockBoundary(el);
      if (block) markBreak();
      for (let child = el.firstChild; child; child = child.nextSibling) {
        walk(child);
      }
      if (block) markBreak();
    };

    walk(root);
  }

  return { text: chars.join(""), nodes, starts, ends };
}

function rootsForRole(
  container: Element,
  role?: "user" | "assistant",
): Element[] {
  if (role === "user") {
    const scoped = Array.from(container.querySelectorAll(".user-message-text"));
    if (scoped.length) return scoped;
  } else if (role === "assistant") {
    const scoped = Array.from(container.querySelectorAll(".chat-response"));
    if (scoped.length) return scoped;
  }
  return Array.from(container.querySelectorAll(FIND_TEXT_ROOT_SELECTOR));
}

function commonSuffixLength(a: string, b: string): number {
  const max = Math.min(a.length, b.length);
  let matched = 0;
  while (
    matched < max &&
    a[a.length - 1 - matched] === b[b.length - 1 - matched]
  ) {
    matched++;
  }
  return matched;
}

function commonPrefixLength(a: string, b: string): number {
  const max = Math.min(a.length, b.length);
  let matched = 0;
  while (matched < max && a[matched] === b[matched]) {
    matched++;
  }
  return matched;
}

/**
 * Picks the best match of `quote` inside `haystack` (both whitespace-normalized),
 * using optional `prefix` and `suffix` context to disambiguate repeated text.
 * Falls back to matching the leading excerpt when a long quote slightly drifts.
 */
export function pickBestQuoteOffset(
  haystack: string,
  quote: string,
  prefix?: string,
  suffix?: string,
): { start: number; end: number } | null {
  const normQuote = normalizeWhitespace(quote);
  if (!haystack || !normQuote) return null;

  const pickFrom = (needle: string): { start: number; end: number } | null => {
    const hits = findTextOffsets(haystack, needle);
    if (!hits.length) return null;
    if (hits.length === 1) return hits[0];

    const normPrefix = normalizeWhitespace(prefix ?? "").toLowerCase();
    const normSuffix = normalizeWhitespace(suffix ?? "").toLowerCase();
    if (!normPrefix && !normSuffix) return hits[0];

    const lowerHaystack = haystack.toLowerCase();
    let best = hits[0];
    let bestScore = -1;
    for (const hit of hits) {
      let score = 0;
      if (normPrefix) {
        const before = lowerHaystack
          .slice(Math.max(0, hit.start - normPrefix.length - 4), hit.start)
          .trimEnd();
        score += commonSuffixLength(before, normPrefix);
      }
      if (normSuffix) {
        const after = lowerHaystack
          .slice(
            hit.end,
            Math.min(lowerHaystack.length, hit.end + normSuffix.length + 4),
          )
          .trimStart();
        score += commonPrefixLength(after, normSuffix);
      }
      if (score > bestScore) {
        bestScore = score;
        best = hit;
      }
    }
    return best;
  };

  const exact = pickFrom(normQuote);
  if (exact) return exact;

  const chars = Array.from(normQuote);
  if (chars.length > 96) {
    const lead = chars.slice(0, 96).join("").trim();
    if (lead.length >= 16) return pickFrom(lead);
  }
  return null;
}

export function extractSelectionAnchor(
  messageElement: Element,
  range: Range,
  role?: "user" | "assistant",
  maxQuoteChars = 1200,
  maxContextChars = 60,
): TextAnchor | null {
  const flat = collectFlattenedText(rootsForRole(messageElement, role));
  if (!flat.text) return null;

  let first = -1;
  let last = -1;
  for (let i = 0; i < flat.nodes.length; i++) {
    const node = flat.nodes[i];
    const startOff = flat.starts[i];
    const endOff = flat.ends[i];
    if (startOff === endOff) continue;
    let cmpStart: number;
    let cmpEnd: number;
    try {
      cmpStart = range.comparePoint(node, startOff);
      cmpEnd = range.comparePoint(node, endOff);
    } catch {
      continue;
    }
    const intersects = cmpStart === 0 || (cmpStart < 0 && cmpEnd > 0);
    if (intersects) {
      if (first < 0) first = i;
      last = i;
    } else if (first >= 0 && cmpStart > 0) {
      break;
    }
  }
  if (first < 0 || last < first) {
    const fallback = normalizeWhitespace(range.toString());
    if (!fallback) return null;
    return {
      quote: Array.from(fallback).slice(0, maxQuoteChars).join(""),
    };
  }

  while (first <= last && flat.text[first] === " ") first++;
  while (last >= first && flat.text[last] === " ") last--;
  if (first > last) return null;

  const rawQuote = flat.text.slice(first, last + 1);
  const quoteChars = Array.from(rawQuote);
  const quote =
    quoteChars.length > maxQuoteChars
      ? quoteChars.slice(0, maxQuoteChars).join("").trimEnd()
      : rawQuote;
  if (!quote) return null;

  const prefixRaw = flat.text.slice(0, first).trimEnd();
  const prefixChars = Array.from(prefixRaw);
  const prefix =
    prefixChars.length > maxContextChars
      ? prefixChars.slice(prefixChars.length - maxContextChars).join("")
      : prefixRaw;

  const truncated = quoteChars.length > maxQuoteChars;
  const suffixRaw = truncated ? "" : flat.text.slice(last + 1).trimStart();
  const suffixChars = Array.from(suffixRaw);
  const suffix =
    suffixChars.length > maxContextChars
      ? suffixChars.slice(0, maxContextChars).join("")
      : suffixRaw;

  return {
    quote,
    ...(prefix ? { prefix } : {}),
    ...(suffix ? { suffix } : {}),
  };
}

export function findClipRange(
  entryElement: Element,
  highlight: ClipHighlight,
): Range | null {
  if (!highlight.quote?.trim()) return null;
  const flat = collectFlattenedText(rootsForRole(entryElement, highlight.role));
  if (!flat.text) return null;
  const hit = pickBestQuoteOffset(
    flat.text,
    highlight.quote,
    highlight.prefix,
    highlight.suffix,
  );
  if (!hit || hit.start >= hit.end) return null;

  const startNode = flat.nodes[hit.start];
  const endNode = flat.nodes[hit.end - 1];
  if (!startNode?.isConnected || !endNode?.isConnected) return null;
  const startOffset = Math.max(
    0,
    Math.min(flat.starts[hit.start], startNode.data.length),
  );
  const endOffset = Math.max(
    0,
    Math.min(flat.ends[hit.end - 1], endNode.data.length),
  );
  const range = entryElement.ownerDocument.createRange();
  range.setStart(startNode, startOffset);
  range.setEnd(endNode, endOffset);
  return range;
}

const CLIP_HIGHLIGHT_NAME = "conversation-clip-reveal";
let clipHighlightTimer = 0;
let clipFlashCleanup: (() => void) | undefined;

export function clearClipHighlight() {
  if (clipHighlightTimer) {
    window.clearTimeout(clipHighlightTimer);
    clipHighlightTimer = 0;
  }
  if (clipFlashCleanup) {
    clipFlashCleanup();
    clipFlashCleanup = undefined;
  }
  if (typeof CSS !== "undefined" && "highlights" in CSS) {
    CSS.highlights.delete(CLIP_HIGHLIGHT_NAME);
  }
}

export function flashClipHighlight(
  entryElement: HTMLElement,
  highlight?: ClipHighlight,
): boolean {
  clearClipHighlight();
  const range = highlight?.quote
    ? findClipRange(entryElement, highlight)
    : null;

  if (range) {
    const startEl =
      range.startContainer.nodeType === Node.ELEMENT_NODE
        ? (range.startContainer as Element)
        : range.startContainer.parentElement;
    const collapsed = startEl?.closest<HTMLElement>(
      '[data-user-message-collapsed="true"]',
    );
    const rangeRect = range.getClientRects()[0] ?? range.getBoundingClientRect();
    if (
      collapsed &&
      (!rangeRect || rangeRect.bottom > collapsed.getBoundingClientRect().bottom - 52)
    ) {
      collapsed.dispatchEvent(new CustomEvent("lever:expand-user-message"));
      requestAnimationFrame(() => {
        if (startEl?.isConnected) {
          startEl.scrollIntoView({ block: "center", behavior: "auto" });
        }
      });
    } else {
      startEl?.scrollIntoView({ block: "center", behavior: "auto" });
    }

    if (
      typeof CSS !== "undefined" &&
      "highlights" in CSS &&
      typeof Highlight !== "undefined"
    ) {
      const hl = new Highlight(range);
      hl.priority = 3;
      CSS.highlights.set(CLIP_HIGHLIGHT_NAME, hl);
      clipHighlightTimer = window.setTimeout(() => {
        CSS.highlights.delete(CLIP_HIGHLIGHT_NAME);
        clipHighlightTimer = 0;
      }, 2200);
      return true;
    }
  }

  const target =
    (highlight?.role
      ? entryElement.querySelector<HTMLElement>(
          `[data-clip-role="${highlight.role}"]`,
        )
      : null) ?? entryElement;
  if (target !== entryElement) {
    target.scrollIntoView({ block: "center", behavior: "auto" });
  }
  target.removeAttribute("data-clip-flash");
  // Restart animation cleanly if the same message is revealed twice.
  void target.offsetWidth;
  target.setAttribute("data-clip-flash", "true");
  clipFlashCleanup = () => {
    target.removeAttribute("data-clip-flash");
  };
  clipHighlightTimer = window.setTimeout(() => {
    clipFlashCleanup?.();
    clipFlashCleanup = undefined;
    clipHighlightTimer = 0;
  }, 1900);
  return Boolean(range);
}

export function clearPanelFindHighlights(panelId: string) {
  if (!panelHighlights.delete(panelId)) return;
  syncGlobalHighlights();
}
