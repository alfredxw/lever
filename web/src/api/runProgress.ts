import type { InfiniteData, QueryClient } from "@tanstack/react-query";
import type { Event, Item, Overview, Run } from "./types.gen";

// Track the highest applied latest-wins revision per device and run item so
// out-of-order frames never regress visible streaming text.
const latestProgressRev = new Map<string, number>();

export function resetProgressRevisions(nodeId?: string): void {
  if (nodeId === undefined) {
    latestProgressRev.clear();
    return;
  }
  const prefix = `${nodeId}:`;
  for (const key of latestProgressRev.keys()) {
    if (key.startsWith(prefix)) {
      latestProgressRev.delete(key);
    }
  }
}

function isActiveRunStatus(status: string): boolean {
  return (
    status === "starting" ||
    status === "running" ||
    status === "waiting_user" ||
    status === "cancelling" ||
    status === "unknown"
  );
}

function isPendingRunStatus(status: string): boolean {
  return status === "queued" || status === "paused" || status === "steering";
}

function runStatusRank(status: string): number {
  if (isPendingRunStatus(status)) return 1;
  if (status === "starting") return 2;
  if (isActiveRunStatus(status)) return 3;
  return 4; // terminal: completed, failed, stopped, cancelled, interrupted, steered, etc.
}

function isTerminalItemStatus(status: string): boolean {
  return (
    Boolean(status) &&
    status !== "running" &&
    status !== "pending" &&
    status !== "starting"
  );
}

function isNewerContinuation(next: Run, previous: Run) {
  if (
    !next.continuationCommandId ||
    (previous.status !== "failed" && previous.status !== "interrupted")
  ) {
    return false;
  }
  if (!previous.continuationCommandId) return true;
  // Each failure advances the unread sequence, which the next attempt
  // inherits. The command ID identifies an attempt, but isn't sortable.
  const sequence = next.unreadSequence ?? 0;
  const prior = previous.unreadSequence ?? 0;
  return (
    sequence > prior ||
    (sequence === prior && sequence > 0 && isActiveRunStatus(next.status))
  );
}

function withLoadedItems(run: Run, fallback: Run): Run {
  if (run.items?.length || !fallback.items?.length) return run;
  return {
    ...run,
    items: fallback.items,
    attachments: run.attachments?.length
      ? run.attachments
      : (fallback.attachments ?? []),
  };
}

/**
 * Merges two snapshots of the same run monotonically:
 * - Terminal status wins within one attempt. A continuation reuses the run ID.
 * - Between active snapshots, the snapshot with more items (or higher lifecycle
 *   rank) wins as the base, while preserving any item that already reached a
 *   terminal status or longer prefix-matching streamed text on the other snapshot.
 * - Returns the unchanged base reference when no fields improve so React memo
 *   checks remain referentially stable.
 */
export function mergeRunSnapshot(primary: Run, secondary: Run | undefined): Run {
  if (!secondary || secondary === primary || secondary.id !== primary.id) {
    return primary;
  }
  const primaryRank = runStatusRank(primary.status);
  const secondaryRank = runStatusRank(secondary.status);
  const primaryItems = Array.isArray(primary.items) ? primary.items : [];
  const secondaryItems = Array.isArray(secondary.items) ? secondary.items : [];

  if (primary.continuationCommandId !== secondary.continuationCommandId) {
    if (isNewerContinuation(primary, secondary))
      return withLoadedItems(primary, secondary);
    if (isNewerContinuation(secondary, primary))
      return withLoadedItems(secondary, primary);
  }
  if (primaryRank === 4 && secondaryRank < 4)
    return withLoadedItems(primary, secondary);
  if (secondaryRank === 4 && primaryRank < 4)
    return withLoadedItems(secondary, primary);
  // A pause advances the unread sequence. On resume the active turn
  // inherits that same sequence, so only a strictly newer pause wins.
  if (primary.status === "paused" || secondary.status === "paused") {
    const pause = primary.status === "paused" ? primary : secondary;
    const other = pause === primary ? secondary : primary;
    if (
      isActiveRunStatus(other.status) &&
      (pause.unreadSequence ?? 0) > (other.unreadSequence ?? 0)
    ) {
      return withLoadedItems(pause, other);
    }
  }
  if (primaryRank === 4 && secondaryRank === 4) {
    if (secondaryItems.length > primaryItems.length) return secondary;
    if (primaryItems.length > secondaryItems.length) return primary;
    const altById = new Map<string, Item>(secondaryItems.map((it) => [it.id, it]));
    let patched = false;
    const mergedItems = primaryItems.map((it) => {
      const alt = altById.get(it.id);
      if (
        alt &&
        typeof alt.text === "string" &&
        typeof it.text === "string" &&
        alt.text.length > it.text.length &&
        alt.text.startsWith(it.text)
      ) {
        patched = true;
        return { ...it, text: alt.text };
      }
      return it;
    });
    return patched ? { ...primary, items: mergedItems } : primary;
  }

  let base = primary;
  let other = secondary;
  if (secondaryRank > primaryRank) {
    base = secondary;
    other = primary;
  } else if (
    secondaryRank === primaryRank &&
    secondaryItems.length > primaryItems.length
  ) {
    base = secondary;
    other = primary;
  }

  const baseItems = Array.isArray(base.items) ? base.items : [];
  const otherItems = Array.isArray(other.items) ? other.items : [];
  let nextItems = baseItems;
  if (baseItems.length === 0 && otherItems.length > 0) {
    nextItems = otherItems;
  } else if (otherItems.length > 0 && otherItems !== baseItems) {
    const otherById = new Map<string, Item>(otherItems.map((it) => [it.id, it]));
    let patched = false;
    const merged = baseItems.map((it) => {
      const alt = otherById.get(it.id);
      if (!alt) return it;
      if (!isTerminalItemStatus(it.status) && isTerminalItemStatus(alt.status)) {
        patched = true;
        return alt;
      }
      if (
        !isTerminalItemStatus(it.status) &&
        typeof alt.text === "string" &&
        typeof it.text === "string" &&
        alt.text.length > it.text.length &&
        alt.text.startsWith(it.text)
      ) {
        patched = true;
        return { ...it, text: alt.text };
      }
      return it;
    });
    if (patched) nextItems = merged;
  }

  const baseAttachments = Array.isArray(base.attachments) ? base.attachments : [];
  const nextAttachments =
    baseAttachments.length === 0 && other.attachments?.length
      ? other.attachments
      : baseAttachments;

  if (nextItems === base.items && nextAttachments === base.attachments) {
    return base;
  }
  return { ...base, items: nextItems, attachments: nextAttachments };
}

export function pickFresherRun(
  liveRun: Run | undefined,
  pageRun: Run | undefined,
): Run | undefined {
  if (!liveRun) return pageRun;
  if (!pageRun) return liveRun;
  return mergeRunSnapshot(liveRun, pageRun);
}

// A partial update must not mark the whole overview fresh or cancel a
// pending refresh. Skip no-op writes, including updates after host removal.
export function patchCachedOverview(
  queryClient: QueryClient,
  update: (old: Overview) => Overview | undefined,
): boolean {
  const key = ["overview"];
  const state = queryClient.getQueryState?.<Overview>(key);
  const old = state?.data ?? queryClient.getQueryData?.<Overview>(key);
  if (!old) return false;
  const next = update(old);
  if (!next || next === old) return false;
  queryClient.setQueryData<Overview>(key, next, { updatedAt: state?.dataUpdatedAt });
  if (state?.isInvalidated) {
    queryClient.getQueryCache().find({ queryKey: key })?.setState({ isInvalidated: true });
  }
  return true;
}

/** Reconcile loaded history with active runs, dropping completed turns. */
export function syncOverviewRunItems(
  queryClient: QueryClient,
  runs: readonly Run[],
): void {
  if (!runs.length) return;
  patchCachedOverview(queryClient, (old) => {
    if (!old.runs?.length) return;
    const byId = new Map(runs.map((r) => [r.id, r]));
    let changed = false;
    const nextRuns: Run[] = [];
    for (const run of old.runs) {
      const fresh = byId.get(run.id);
      if (!fresh) {
        nextRuns.push(run);
        continue;
      }
      const merged = mergeRunSnapshot(fresh, run);
      if (runStatusRank(merged.status) === 4) {
        changed = true;
        continue;
      }
      if (merged !== run) changed = true;
      nextRuns.push(merged);
    }
    return changed ? { ...old, runs: nextRuns } : undefined;
  });
}

export function applyRunProgress(run: Run, event: Event): Run {
  const patch = event.progress;
  if (!patch || run.id !== event.runId || run.status !== "running") return run;
  const index = run.items?.findIndex((item) => item.id === patch.id) ?? -1;
  const item = run.items?.[index];
  if (!item || item.kind !== patch.kind || item.status !== "running")
    return run;

  const key = `${event.nodeId ?? ""}:${run.id}:${patch.id}`;
  const rev = patch.rev ?? 0;
  const prevRev = latestProgressRev.get(key) ?? 0;
  if (rev > 0 && rev < prevRev) return run;

  let text: string;
  if (typeof patch.text === "string" && patch.text.length > 0) {
    // Latest-wins direct replacement: resilient to dropped intermediate frames.
    text = patch.text;
    if (rev === 0 && text.length < item.text.length) {
      return run;
    }
  } else if (typeof patch.delta === "string" && patch.delta.length > 0) {
    // Checkpoint-anchored UTF-16 offset + delta: O(N) wire size, stateless,
    // and self-healing across dropped or coalesced frames. If the local item
    // has not caught up to the checkpoint offset yet, skip without advancing
    // latestProgressRev so the next frame applies once the durable run arrives.
    const offset = patch.offset ?? 0;
    if (offset < 0 || item.text.length < offset) {
      return run;
    }
    text = item.text.slice(0, offset) + patch.delta;
    if (rev === 0 && text.length < item.text.length) {
      return run;
    }
  } else {
    const base = patch.base ?? "";
    const append = patch.append ?? "";
    text = base + append;
    if (
      !item.text.startsWith(base) ||
      !text.startsWith(item.text)
    ) {
      return run;
    }
  }

  if (rev > 0) {
    if (latestProgressRev.has(key)) {
      latestProgressRev.delete(key);
    } else if (latestProgressRev.size >= 512) {
      const oldest = latestProgressRev.keys().next().value;
      if (oldest !== undefined) latestProgressRev.delete(oldest);
    }
    latestProgressRev.set(key, rev);
  }
  if (text === item.text) return run;
  const items = run.items!.slice();
  items[index] = { ...item, text };
  return { ...run, items };
}

export function progressRuns(runs: Run[], event: Event): Run[] | undefined {
  const index = runs.findIndex((run) => run.id === event.runId);
  if (index < 0) return;
  const next = applyRunProgress(runs[index], event);
  if (next === runs[index]) return;
  const updated = runs.slice();
  updated[index] = next;
  return updated;
}

export function progressHistory<Page extends { runs: Run[] }>(
  history: InfiniteData<Page> | undefined,
  event: Event,
): InfiniteData<Page> | undefined {
  if (!history) return;
  let changed = false;
  const pages = history.pages.map((page) => {
    const runs = progressRuns(page.runs, event);
    if (!runs) return page;
    changed = true;
    return { ...page, runs };
  });
  return changed ? { ...history, pages } : undefined;
}
