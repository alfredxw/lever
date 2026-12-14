import type {
  ConversationFindMatch,
  Run,
  SharedMessage,
  TopicSource,
} from "../../api/types.gen.ts";
import { findTextOffsets } from "./conversationFindDom.ts";
import {
  isRetainedCompletedText,
  isRetainedSharedAssistantText,
} from "./runActivityLogic.ts";
import { buildTopicPreview, formatTopicPreviewText } from "./topicPreview.ts";

export type FindEntryHit = {
  entryId: string;
  anchorId?: string;
  subSessionId?: string;
  count: number;
};

export type FindOccurrence = {
  entryId: string;
  anchorId?: string;
  subSessionId?: string;
  occurrenceIndex: number;
  globalIndex: number;
};

export type FindAnchor = {
  entryId: string;
  occurrenceIndex: number;
};

export function countTextOccurrences(text: string, query: string): number {
  const trimmed = query.trim();
  if (!text || !trimmed) return 0;
  const formatted = formatTopicPreviewText(text);
  if (!formatted) return 0;
  return findTextOffsets(formatted, trimmed.replace(/\s+/g, " ")).length;
}

export function countLocalRunMatches(
  run: Run,
  query: string,
  includeUser = true,
): number {
  const trimmed = query.trim();
  if (!trimmed || run.superseded) return 0;

  let total = 0;
  if (includeUser && !run.delegationReceipts?.length && run.input) {
    total += countTextOccurrences(run.input, trimmed);
  }

  const ordinaryItems = run.items.filter(
    (item) => item.kind !== "subagent" && item.kind !== "question",
  );
  const hasInteractive = run.items.some(
    (item) => item.kind === "user" || item.kind === "question",
  );
  const lastItem = ordinaryItems.at(-1);
  const hasActivity =
    (run.stepCount ?? 0) > 0 ||
    ordinaryItems.some(
      (item) => item.kind !== "text" && item.kind !== "user",
    );
  const collapseWork =
    run.status === "completed" &&
    !hasInteractive &&
    hasActivity &&
    lastItem?.kind === "text";

  const visibleItems = !collapseWork
    ? ordinaryItems
    : ordinaryItems.filter(
        (item, index) =>
          index === ordinaryItems.length - 1 ||
          item.kind === "user" ||
          isRetainedCompletedText(item, run.continued),
      );

  for (const item of visibleItems) {
    if (item.kind === "user" && item.message?.input) {
      total += countTextOccurrences(item.message.input, trimmed);
    } else if (item.kind === "text" && item.text) {
      total += countTextOccurrences(item.text, trimmed);
    }
  }
  return total;
}

export function countLocalTopicSourceMatches(
  source: TopicSource,
  query: string,
): number {
  const trimmed = query.trim();
  if (!trimmed) return 0;
  let total = countTextOccurrences(source.message.input, trimmed);
  for (const item of source.items) {
    if (item.kind === "user" && item.message?.input) {
      total += countTextOccurrences(item.message.input, trimmed);
    } else if (item.kind === "text" && item.text) {
      total += countTextOccurrences(item.text, trimmed);
    }
  }
  return total;
}

export function countLocalTopicCardMatches(
  root: Run,
  previewRuns: Run[],
  replyCount: number,
  query: string,
): number {
  const trimmed = query.trim();
  if (!trimmed) return 0;
  let total = countTextOccurrences(root.input, trimmed);
  const runsMap = new Map<number, Run>(
    root.superseded ? [] : [[root.sequence, root]],
  );
  for (const run of previewRuns) {
    runsMap.set(run.sequence, run);
  }
  const merged = [...runsMap.values()].sort((a, b) => a.sequence - b.sequence);
  const preview = buildTopicPreview({
    root,
    runs: merged,
    replyCount,
    previewLoaded: true,
  });
  for (const item of preview.items) {
    total += findTextOffsets(item.text, trimmed.replace(/\s+/g, " ")).length;
  }
  return total;
}

function isSharedAssistantOutput(message: SharedMessage): boolean {
  return (
    message.kind !== "tool" &&
    message.kind !== "reasoning" &&
    (Boolean(message.text.trim()) || Boolean(message.images?.length))
  );
}

export function countLocalSharedTurnMatches(
  prompt: SharedMessage | undefined,
  reply: readonly SharedMessage[],
  query: string,
): number {
  const trimmed = query.trim();
  if (!trimmed) return 0;
  let total = prompt?.text ? countTextOccurrences(prompt.text, trimmed) : 0;
  const output = reply.filter(isSharedAssistantOutput);
  const terminal = output.some((message) => message.kind === "final")
    ? undefined
    : output.filter((message) => message.kind !== "image").at(-1);
  for (const message of output) {
    if (message === terminal || isRetainedSharedAssistantText(message)) {
      if (message.text) total += countTextOccurrences(message.text, trimmed);
    }
  }
  return total;
}

export function fromBackendMatches(
  matches: readonly ConversationFindMatch[] | undefined,
): FindEntryHit[] {
  if (!matches?.length) return [];
  return matches
    .filter((item) => item.count > 0)
    .map((item) => ({
      entryId: item.entryId,
      anchorId: item.anchorId || undefined,
      subSessionId: item.subSessionId || undefined,
      count: item.count,
    }));
}

/**
 * Merges chronological backend hits with in-memory loaded hits and live DOM
 * counts for currently mounted entries.
 */
export function mergeFindHits({
  backendHits,
  backendReady,
  localHits,
  loadedOrder,
  domCounts,
}: {
  backendHits: readonly FindEntryHit[];
  backendReady: boolean;
  localHits: readonly FindEntryHit[];
  loadedOrder: readonly string[];
  domCounts: ReadonlyMap<string, number>;
}): FindEntryHit[] {
  const loadedIndex = new Map<string, number>();
  for (let i = 0; i < loadedOrder.length; i++) {
    loadedIndex.set(loadedOrder[i], i);
  }

  let combined: FindEntryHit[];
  if (!backendReady) {
    combined = localHits.map((hit) => ({ ...hit }));
  } else {
    combined = backendHits.map((hit) => ({ ...hit }));
    const existing = new Map<string, FindEntryHit>();
    for (const hit of combined) {
      existing.set(hit.entryId, hit);
    }

    // Merge local hits that are newer/streaming or not yet returned by backend.
    const extras: FindEntryHit[] = [];
    for (const local of localHits) {
      const prev = existing.get(local.entryId);
      if (prev) {
        if (!prev.anchorId && local.anchorId) prev.anchorId = local.anchorId;
        if (local.count > prev.count) prev.count = local.count;
      } else {
        extras.push({ ...local });
      }
    }

    for (const extra of extras) {
      const extraLoadedPos = loadedIndex.get(extra.entryId);
      if (extraLoadedPos === undefined) {
        combined.push(extra);
        continue;
      }
      // Insert right before the first combined entry that appears later in loadedOrder.
      let insertAt = combined.length;
      for (let i = 0; i < combined.length; i++) {
        const pos = loadedIndex.get(combined[i].entryId);
        if (pos !== undefined && pos > extraLoadedPos) {
          insertAt = i;
          break;
        }
      }
      combined.splice(insertAt, 0, extra);
    }
  }

  // Reconcile currently mounted entries with exact DOM occurrence counts.
  const reconciled: FindEntryHit[] = [];
  for (const hit of combined) {
    if (domCounts.has(hit.entryId)) {
      const exact = domCounts.get(hit.entryId) ?? 0;
      if (exact > 0) {
        reconciled.push({ ...hit, count: exact });
      } else if (hit.subSessionId) {
        // Inactive comparison tab: keep hit so navigating to it can activate the matching tab.
        reconciled.push(hit);
      }
    } else if (hit.count > 0) {
      reconciled.push(hit);
    }
  }

  // Also include any mounted DOM entry that matched locally (e.g., comparison active tab)
  // even if not yet present in backendHits/localHits.
  const presentIds = new Set(reconciled.map((hit) => hit.entryId));
  for (const [entryId, count] of domCounts.entries()) {
    if (count <= 0 || presentIds.has(entryId)) continue;
    const pos = loadedIndex.get(entryId);
    const hit: FindEntryHit = { entryId, count };
    if (pos === undefined) {
      reconciled.push(hit);
      continue;
    }
    let insertAt = reconciled.length;
    for (let i = 0; i < reconciled.length; i++) {
      const otherPos = loadedIndex.get(reconciled[i].entryId);
      if (otherPos !== undefined && otherPos > pos) {
        insertAt = i;
        break;
      }
    }
    reconciled.splice(insertAt, 0, hit);
  }

  return reconciled;
}

export function totalFindOccurrences(hits: readonly FindEntryHit[]): number {
  let total = 0;
  for (const hit of hits) total += hit.count;
  return total;
}

export function resolveFindOccurrence(
  hits: readonly FindEntryHit[],
  globalIndex: number,
): FindOccurrence | null {
  if (globalIndex < 0) return null;
  let offset = 0;
  for (const hit of hits) {
    if (globalIndex < offset + hit.count) {
      return {
        entryId: hit.entryId,
        anchorId: hit.anchorId,
        subSessionId: hit.subSessionId,
        occurrenceIndex: globalIndex - offset,
        globalIndex,
      };
    }
    offset += hit.count;
  }
  return null;
}

export function locateAnchorOccurrence(
  hits: readonly FindEntryHit[],
  anchor: FindAnchor,
): number {
  let offset = 0;
  for (const hit of hits) {
    if (hit.entryId === anchor.entryId) {
      return offset + Math.min(anchor.occurrenceIndex, Math.max(0, hit.count - 1));
    }
    offset += hit.count;
  }
  return -1;
}

export function stepFindIndex(
  currentIndex: number,
  total: number,
  delta: number,
): number {
  if (total <= 0) return -1;
  if (currentIndex < 0) return delta >= 0 ? 0 : total - 1;
  return (((currentIndex + delta) % total) + total) % total;
}

/**
 * Picks the most intuitive initial match index when the user types a new query:
 * 1. First match already visible inside the viewport (no unexpected scroll jump).
 * 2. Otherwise, the nearest match above the viewport (most recent match when at bottom).
 * 3. Otherwise, the first match below the viewport (index 0).
 */
export function pickInitialFindIndex({
  hits,
  visibleFirstMatch,
  loadedOrder,
  firstVisibleLoadedIndex,
  hasNewer,
}: {
  hits: readonly FindEntryHit[];
  visibleFirstMatch?: FindAnchor | null;
  loadedOrder: readonly string[];
  firstVisibleLoadedIndex?: number;
  hasNewer: boolean;
}): number {
  const total = totalFindOccurrences(hits);
  if (total === 0) return -1;

  if (visibleFirstMatch) {
    const idx = locateAnchorOccurrence(hits, visibleFirstMatch);
    if (idx >= 0) return idx;
  }

  const loadedIndex = new Map<string, number>();
  for (let i = 0; i < loadedOrder.length; i++) {
    loadedIndex.set(loadedOrder[i], i);
  }

  if (firstVisibleLoadedIndex !== undefined) {
    let offset = 0;
    let lastBefore = -1;
    // Track whether we have passed the loaded window into unloaded newer hits.
    let seenLoaded = false;
    for (const hit of hits) {
      const pos = loadedIndex.get(hit.entryId);
      if (pos !== undefined) {
        seenLoaded = true;
        if (pos < firstVisibleLoadedIndex) {
          lastBefore = offset + hit.count - 1;
        }
      } else if (!seenLoaded && !hasNewer) {
        // When viewing the latest window, any unloaded hit is guaranteed to be earlier history.
        lastBefore = offset + hit.count - 1;
      }
      offset += hit.count;
    }
    if (lastBefore >= 0) return lastBefore;
    return 0;
  }

  return hasNewer ? 0 : total - 1;
}
